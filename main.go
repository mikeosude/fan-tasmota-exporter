package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	rpio "github.com/stianeikeland/go-rpio/v4"
	"gopkg.in/yaml.v3"
)

type Config struct {
	Server struct {
		Listen string `yaml:"listen"`
	} `yaml:"server"`

	RaspberryPi struct {
		FanPWMGPIO       int    `yaml:"fan_pwm_gpio"`
		FanTachGPIO      int    `yaml:"fan_tach_gpio"`
		DHTGPIO          int    `yaml:"dht_gpio"`
		DHTType          string `yaml:"dht_type"`
		PWMFrequencyHz   int    `yaml:"pwm_frequency_hz"`
		TachPulsesPerRev int    `yaml:"tach_pulses_per_rev"`
	} `yaml:"raspberry_pi"`

	Fan struct {
		DefaultDutyPercent float64 `yaml:"default_duty_percent"`
		Curve              []struct {
			TempC       float64 `yaml:"temp_c"`
			DutyPercent float64 `yaml:"duty_percent"`
		} `yaml:"curve"`
	} `yaml:"fan"`

	Tasmota struct {
		Enabled               bool   `yaml:"enabled"`
		Name                  string `yaml:"name"`
		IP                    string `yaml:"ip"`
		Username              string `yaml:"username"`
		Password              string `yaml:"password"`
		ScrapeIntervalSeconds int    `yaml:"scrape_interval_seconds"`
	} `yaml:"tasmota"`

	Labels map[string]string `yaml:"labels"`
}

type DHTReading struct {
	Valid    bool    `json:"valid"`
	TempC    float64 `json:"temp_c"`
	Humidity float64 `json:"humidity"`
}

var (
	cfg Config

	pulseCount uint64
	pulseLock  sync.Mutex

	tempGauge = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "sensor_temperature_celsius",
		Help: "Temperature in Celsius from DHT sensor.",
	})
	humidityGauge = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "sensor_humidity_percent",
		Help: "Humidity percentage from DHT sensor.",
	})
	fanRPMGauge = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "fan_rpm",
		Help: "Fan RPM calculated from tach pulses.",
	})
	fanDutyGauge = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "fan_pwm_duty_percent",
		Help: "Fan PWM duty cycle percentage.",
	})
	fanTachPulses = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "fan_tach_pulses_total",
		Help: "Total fan tach pulses observed.",
	})
	sensorErrors = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "sensor_read_errors_total",
		Help: "Total DHT read failures.",
	})
	tasmotaErrors = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "tasmota_scrape_errors_total",
		Help: "Total Tasmota scrape failures.",
	})

	tasmotaVoltage         = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "tasmota_voltage_volts", Help: "Tasmota voltage in volts."}, []string{"name", "ip"})
	tasmotaCurrent         = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "tasmota_current_amperes", Help: "Tasmota current in amperes."}, []string{"name", "ip"})
	tasmotaPower           = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "tasmota_active_power_watts", Help: "Tasmota active power in watts."}, []string{"name", "ip"})
	tasmotaApparentPower   = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "tasmota_apparent_power_va", Help: "Tasmota apparent power in VA."}, []string{"name", "ip"})
	tasmotaReactivePower   = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "tasmota_reactive_power_var", Help: "Tasmota reactive power in var."}, []string{"name", "ip"})
	tasmotaPowerFactor     = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "tasmota_power_factor", Help: "Tasmota power factor."}, []string{"name", "ip"})
	tasmotaEnergyToday     = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "tasmota_energy_today_kwh", Help: "Tasmota energy today in kWh."}, []string{"name", "ip"})
	tasmotaEnergyYesterday = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "tasmota_energy_yesterday_kwh", Help: "Tasmota energy yesterday in kWh."}, []string{"name", "ip"})
	tasmotaEnergyTotal     = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "tasmota_energy_total_kwh", Help: "Tasmota total energy in kWh."}, []string{"name", "ip"})
	tasmotaInfo            = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "tasmota_info", Help: "Tasmota device information."}, []string{"name", "ip", "firmware", "hostname", "module"})
)

func loadConfig(path string) Config {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("failed to read config %s: %v", path, err)
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		log.Fatalf("failed to parse config: %v", err)
	}
	if c.Server.Listen == "" {
		c.Server.Listen = "0.0.0.0:9817"
	}
	if c.RaspberryPi.TachPulsesPerRev == 0 {
		c.RaspberryPi.TachPulsesPerRev = 2
	}
	if c.RaspberryPi.PWMFrequencyHz == 0 {
		c.RaspberryPi.PWMFrequencyHz = 25000
	}
	if c.RaspberryPi.DHTType == "" {
		c.RaspberryPi.DHTType = "DHT22"
	}
	if c.Tasmota.ScrapeIntervalSeconds == 0 {
		c.Tasmota.ScrapeIntervalSeconds = 15
	}
	return c
}

func setFanDuty(percent float64) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	pwmPin := rpio.Pin(cfg.RaspberryPi.FanPWMGPIO)
	pwmPin.Mode(rpio.Pwm)
	pwmPin.Freq(cfg.RaspberryPi.PWMFrequencyHz)
	pwmPin.DutyCycle(uint32(percent*10), 1000)
	fanDutyGauge.Set(percent)
}

func dutyFromTemp(temp float64) float64 {
	duty := cfg.Fan.DefaultDutyPercent
	for _, point := range cfg.Fan.Curve {
		if temp >= point.TempC {
			duty = point.DutyPercent
		}
	}
	return duty
}

func readDHTLoop() {
	for {
		out, err := exec.Command("/opt/fan-tasmota-exporter/scripts/read_dht.py", "--gpio", strconv.Itoa(cfg.RaspberryPi.DHTGPIO), "--type", cfg.RaspberryPi.DHTType).Output()
		if err != nil {
			sensorErrors.Inc()
			log.Printf("DHT read failed: %v", err)
			time.Sleep(30 * time.Second)
			continue
		}
		var reading DHTReading
		if err := json.Unmarshal(out, &reading); err != nil || !reading.Valid {
			sensorErrors.Inc()
			log.Printf("DHT invalid response: %s", string(out))
			time.Sleep(30 * time.Second)
			continue
		}
		tempGauge.Set(reading.TempC)
		humidityGauge.Set(reading.Humidity)
		setFanDuty(dutyFromTemp(reading.TempC))
		time.Sleep(30 * time.Second)
	}
}

func tachLoop() {
	tachPin := rpio.Pin(cfg.RaspberryPi.FanTachGPIO)
	tachPin.Input()
	tachPin.PullUp()
	last := tachPin.Read()
	for {
		current := tachPin.Read()
		// Count falling edge. PC fan tach is usually open collector and pulls low.
		if last == rpio.High && current == rpio.Low {
			pulseLock.Lock()
			pulseCount++
			pulseLock.Unlock()
			fanTachPulses.Inc()
		}
		last = current
		time.Sleep(1 * time.Millisecond)
	}
}

func rpmLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var lastCount uint64
	for range ticker.C {
		pulseLock.Lock()
		currentCount := pulseCount
		pulseLock.Unlock()
		delta := currentCount - lastCount
		lastCount = currentCount
		rpm := (float64(delta) / float64(cfg.RaspberryPi.TachPulsesPerRev)) * 12
		fanRPMGauge.Set(rpm)
	}
}

func fetchJSON(url, username, password string, target any) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if username != "" {
		req.SetBasicAuth(username, password)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("http status %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(target)
}

func tasmotaLoop() {
	interval := time.Duration(cfg.Tasmota.ScrapeIntervalSeconds) * time.Second
	for {
		collectTasmotaEnergy(cfg.Tasmota.Name, cfg.Tasmota.IP)
		collectTasmotaInfo(cfg.Tasmota.Name, cfg.Tasmota.IP)
		time.Sleep(interval)
	}
}

func collectTasmotaEnergy(name, ip string) {
	var data map[string]any
	url := fmt.Sprintf("http://%s/cm?cmnd=Status%%208", ip)
	if err := fetchJSON(url, cfg.Tasmota.Username, cfg.Tasmota.Password, &data); err != nil {
		tasmotaErrors.Inc()
		log.Printf("Tasmota energy scrape failed: %v", err)
		return
	}
	statusSNS, ok := data["StatusSNS"].(map[string]any)
	if !ok {
		tasmotaErrors.Inc()
		return
	}
	energy, ok := statusSNS["ENERGY"].(map[string]any)
	if !ok {
		tasmotaErrors.Inc()
		return
	}
	setGauge := func(g *prometheus.GaugeVec, key string) {
		if v, ok := energy[key].(float64); ok {
			g.WithLabelValues(name, ip).Set(v)
		}
	}
	setGauge(tasmotaVoltage, "Voltage")
	setGauge(tasmotaCurrent, "Current")
	setGauge(tasmotaPower, "Power")
	setGauge(tasmotaApparentPower, "ApparentPower")
	setGauge(tasmotaReactivePower, "ReactivePower")
	setGauge(tasmotaPowerFactor, "Factor")
	setGauge(tasmotaEnergyToday, "Today")
	setGauge(tasmotaEnergyYesterday, "Yesterday")
	setGauge(tasmotaEnergyTotal, "Total")
}

func collectTasmotaInfo(name, ip string) {
	var data map[string]any
	url := fmt.Sprintf("http://%s/cm?cmnd=Status%%200", ip)
	if err := fetchJSON(url, cfg.Tasmota.Username, cfg.Tasmota.Password, &data); err != nil {
		tasmotaErrors.Inc()
		log.Printf("Tasmota info scrape failed: %v", err)
		return
	}
	statusFWR, _ := data["StatusFWR"].(map[string]any)
	statusNET, _ := data["StatusNET"].(map[string]any)
	status, _ := data["Status"].(map[string]any)
	firmware := fmt.Sprint(statusFWR["Version"])
	hostname := fmt.Sprint(statusNET["Hostname"])
	module := fmt.Sprint(status["Module"])
	tasmotaInfo.WithLabelValues(name, ip, firmware, hostname, module).Set(1)
}

func dutyHandler(w http.ResponseWriter, r *http.Request) {
	dutyStr := r.URL.Query().Get("duty")
	if dutyStr == "" {
		http.Error(w, "missing duty query parameter", http.StatusBadRequest)
		return
	}
	duty, err := strconv.ParseFloat(dutyStr, 64)
	if err != nil {
		http.Error(w, "invalid duty value", http.StatusBadRequest)
		return
	}
	setFanDuty(duty)
	_, _ = w.Write([]byte("ok\n"))
}

func healthHandler(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok\n")) }

func main() {
	configPath := flag.String("config", "/etc/fan-tasmota-exporter/config.yml", "config file path")
	flag.Parse()
	cfg = loadConfig(*configPath)

	prometheus.MustRegister(tempGauge, humidityGauge, fanRPMGauge, fanDutyGauge, fanTachPulses, sensorErrors, tasmotaErrors, tasmotaVoltage, tasmotaCurrent, tasmotaPower, tasmotaApparentPower, tasmotaReactivePower, tasmotaPowerFactor, tasmotaEnergyToday, tasmotaEnergyYesterday, tasmotaEnergyTotal, tasmotaInfo)

	if err := rpio.Open(); err != nil {
		log.Fatalf("failed to open GPIO: %v", err)
	}
	defer rpio.Close()
	setFanDuty(cfg.Fan.DefaultDutyPercent)

	go tachLoop()
	go rpmLoop()
	go readDHTLoop()
	if cfg.Tasmota.Enabled {
		go tasmotaLoop()
	}

	http.Handle("/metrics", promhttp.Handler())
	http.HandleFunc("/healthz", healthHandler)
	http.HandleFunc("/fan/set", dutyHandler)
	log.Printf("fan-tasmota-exporter listening on %s", cfg.Server.Listen)
	log.Fatal(http.ListenAndServe(cfg.Server.Listen, nil))
}
