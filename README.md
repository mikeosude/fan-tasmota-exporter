# Fan + Rack Sensor + Tasmota Prometheus Exporter

A Raspberry Pi based rack observability node that controls 12V PWM fans, reads fan tach/RPM, collects temperature and humidity from a DHT sensor, scrapes a Sonoff S31 flashed with Tasmota, and exposes everything as Prometheus metrics for Grafana Alloy to remote write into Mimir.

This repository is built from a real homelab project and is intended to be reproducible by someone else.

## What This Project Does

The exporter exposes:

- Fan PWM duty cycle
- Fan tachometer RPM
- DHT temperature
- DHT humidity
- Tasmota/Sonoff S31 voltage
- Tasmota/Sonoff S31 current
- Tasmota/Sonoff S31 active/apparent/reactive power
- Tasmota/Sonoff S31 power factor
- Tasmota/Sonoff S31 daily and total energy
- Tasmota firmware/device info

The local exporter listens on:

```text
http://<pi-ip>:9817/metrics
```

Grafana Alloy scrapes this endpoint and ships the data to Mimir.

---

## Final Architecture

```text
Raspberry Pi Zero
├── 12V PWM fan hub
│   ├── PWM control from GPIO18 / physical pin 12
│   └── Tach feedback to GPIO23 / physical pin 16
├── DHT22 / AM2302 validation sensor
│   └── DATA to GPIO4 / physical pin 7
├── Sonoff S31 flashed with Tasmota
│   └── Scraped over Wi-Fi using HTTP
├── fan-tasmota-exporter
│   ├── Controls PWM
│   ├── Counts tach pulses
│   ├── Reads DHT through pigpio_dht helper script
│   ├── Scrapes Tasmota JSON
│   └── Exposes Prometheus metrics
└── Grafana Alloy
    └── Scrapes exporter and remote_writes to Mimir
```

---

## Hardware Used

- Raspberry Pi Zero
- 12V PWM fans
- SilverStone CPF04 PWM fan hub
- 12V DC adapter
- 12V to 5V micro USB converter for the Pi
- DHT22 / AM2302 3-pin temperature and humidity module
- Sonoff S31 smart plug flashed with Tasmota
- Rack blank panel / ventilated blank panel

---

## Wiring

### Fan PWM

```text
Fan hub PWM input  -> Raspberry Pi GPIO18 / physical pin 12
Fan hub GND        -> shared ground with Pi and 12V adapter
Fan hub 12V        -> 12V adapter positive
```

### Fan Tach

```text
Fan hub tach output -> Raspberry Pi GPIO23 / physical pin 16
```

Important lesson from the build: the SilverStone CPF04 fan hub only exposes tach feedback from one specific fan port. If that tach-supported port is empty, PWM will work but RPM will stay at 0.

For this build, no external tach pull-up resistor was ultimately needed because the fan hub provided a usable tach signal. If your hub does not, add a 10k resistor as a pull-up:

```text
3.3V / physical pin 17 ---- 10kΩ ---- GPIO23 / physical pin 16
                                      |
                                      +---- fan tach wire
```

Do not pull tach to 5V.

### DHT22 / AM2302 Sensor

```text
DHT VCC  -> 3.3V / physical pin 1
DHT DATA -> GPIO4 / physical pin 7
DHT GND  -> GND / physical pin 9
```

The DHT sensor used in the original build was treated as a validation sensor. DHT sensors can be flaky and should be replaced with a better I2C sensor such as BME280 or SHT31 for long-term production alerting.

---

## Software Dependencies

Install OS packages:

```bash
sudo apt update
sudo apt install -y git unzip build-essential python3-pip python3-pigpio pigpio-tools
```

Install the Python DHT helper dependency:

```bash
sudo pip3 install pigpio-dht --break-system-packages
```

Install Go if needed. The original build tested with Go 1.24.4, but the module is written for Go 1.22+.

---

## pigpio Setup

The DHT helper script depends on the pigpio daemon running on localhost port 8888.

If your distro provides `pigpiod`, use the package version. If not, build from source:

```bash
cd /tmp
wget https://github.com/joan2937/pigpio/archive/master.zip
unzip master.zip
cd pigpio-master
make
sudo make install
sudo ldconfig
```

Install the service file from this repo:

```bash
sudo cp deploy/pigpiod.service /etc/systemd/system/pigpiod.service
sudo systemctl daemon-reload
sudo systemctl enable --now pigpiod
```

Validate pigpio:

```bash
pigs t
```

A successful response is usually:

```text
0
```

---

## Build the Exporter

Clone or copy this repository to the Pi:

```bash
sudo mkdir -p /opt/fan-tasmota-exporter
sudo cp -r . /opt/fan-tasmota-exporter/
cd /opt/fan-tasmota-exporter
```

Build:

```bash
go mod tidy
go build -o fan-tasmota-exporter .
```

Install config:

```bash
sudo mkdir -p /etc/fan-tasmota-exporter
sudo cp config.yml /etc/fan-tasmota-exporter/config.yml
```

Edit the config:

```bash
sudo nano /etc/fan-tasmota-exporter/config.yml
```

At minimum, set:

```yaml
tasmota:
  enabled: true
  name: "sonoff_s31"
  ip: "10.10.0.195"
```

---

## Run Manually

```bash
sudo /opt/fan-tasmota-exporter/fan-tasmota-exporter --config /etc/fan-tasmota-exporter/config.yml
```

In another shell:

```bash
curl -s http://127.0.0.1:9817/metrics | grep -E 'fan_|sensor_|tasmota_'
```

Manual fan control test:

```bash
curl "http://127.0.0.1:9817/fan/set?duty=75"
```

---

## Install as a Service

```bash
sudo cp deploy/fan-tasmota-exporter.service /etc/systemd/system/fan-tasmota-exporter.service
sudo systemctl daemon-reload
sudo systemctl enable --now fan-tasmota-exporter
sudo systemctl status fan-tasmota-exporter
```

Check logs:

```bash
journalctl -u fan-tasmota-exporter -f
```

---

## Grafana Alloy Scrape Config

Example config is included at:

```text
deploy/alloy-fan-tasmota.alloy
```

Example:

```hcl
prometheus.scrape "fan_tasmota_exporter" {
  targets = [
    {
      "__address__" = "127.0.0.1:9817",
      "job"         = "fan-tasmota-exporter",
      "host"        = constants.hostname,
      "site"        = "homelab",
      "location"    = "rack",
    },
  ]

  scrape_interval = "15s"
  forward_to      = [prometheus.remote_write.mimir.receiver]
}
```

Restart Alloy after adding the scrape:

```bash
sudo systemctl restart alloy
```

---

## Metrics Exposed

### Fan Metrics

```text
fan_pwm_duty_percent
fan_rpm
fan_tach_pulses_total
```

### DHT Sensor Metrics

```text
sensor_temperature_celsius
sensor_humidity_percent
sensor_read_errors_total
```

### Tasmota Metrics

```text
tasmota_voltage_volts
tasmota_current_amperes
tasmota_active_power_watts
tasmota_apparent_power_va
tasmota_reactive_power_var
tasmota_power_factor
tasmota_energy_today_kwh
tasmota_energy_yesterday_kwh
tasmota_energy_total_kwh
tasmota_info
tasmota_scrape_errors_total
```

---

## Final Pre-Prod Validation Snapshot

A successful pre-prod run looked like this:

```text
fan_pwm_duty_percent 50
fan_rpm 396
fan_tach_pulses_total 5068
sensor_temperature_celsius 22.8
sensor_humidity_percent 38.7
sensor_read_errors_total 14
tasmota_active_power_watts{ip="10.10.0.195",name="sonoff_s31"} 437
tasmota_voltage_volts{ip="10.10.0.195",name="sonoff_s31"} 121
tasmota_current_amperes{ip="10.10.0.195",name="sonoff_s31"} 4.229
tasmota_scrape_errors_total 0
tasmota_info{firmware="15.3.0(release-tasmota)",hostname="tasmota-0D1114-4372",ip="10.10.0.195",module="41",name="sonoff_s31"} 1
```

Pre-prod decision: GO.

Production decision: conditional GO after soak testing and replacing the DHT validation sensor with a more stable I2C sensor.

---

## Troubleshooting Notes From the Original Build

### PWM Worked, Tach Stayed at 0

Symptom:

```text
fan_rpm 0
fan_tach_pulses_total 0
```

Root cause:

The tach-supported port on the SilverStone CPF04 hub was empty. PWM controlled all fans, but no tach signal was being returned.

Fix:

Move one fan to the tach-supported port.

### Resistor Was Not Needed

A 10k resistor was tested as a tach pull-up, but once the correct hub port was used, the tach signal worked without the external resistor.

### DHT Sensor Intermittent Reads

DHT sensors can fail reads. This is expected behavior. The exporter retries through the Python helper script and exposes `sensor_read_errors_total`.

For production, replace DHT with:

- BME280
- SHT31

### pigpio Daemon Not Running

Symptom:

```text
Can't connect to pigpio at localhost(8888)
```

Fix:

```bash
sudo systemctl start pigpiod
pigs t
```

---

## Suggested Alerts

Use DHT metrics for visibility only during pre-prod. Do not use them as production alert sources until the probe is replaced.

Good production-style alerts:

```promql
up{job="fan-tasmota-exporter"} == 0
```

```promql
fan_rpm == 0
```

```promql
increase(tasmota_scrape_errors_total[10m]) > 0
```

```promql
tasmota_voltage_volts < 110 or tasmota_voltage_volts > 130
```

---

## Project Timeline / Build Story

This project was built publicly as a series of teaser posts.

### Teaser 1: Physical Layer Concept

The first teaser introduced the idea of extending Grafana observability beyond servers and applications into rack-level telemetry:

- Fan RPM
- Temperature
- Humidity
- Power consumption
- Tasmota/Sonoff S31 power telemetry

The design was tied into a broader Infrastructure as Code direction: build clean, efficient systems around Grafana LGTM, Alloy, Ansible, Go, and open source tooling.

### Teaser 2: Hardware Arrival

The next teaser showed the rack blank panel, fans, Raspberry Pi Zero, and sensor parts arriving. The plan was to build a smart monitored rack mount cooling system with:

- 12V to 5V micro USB adapter
- Raspberry Pi Zero
- 80mm fans
- Temperature/humidity sensor
- Rack panel

### Teaser 3: Late-Night Debugging

The real engineering lesson came during the late-night build.

A tach issue led to troubleshooting GPIO, pull-up resistors, and wiring, only to discover the actual issue: the fan was not connected to the fan hub port that exposes tach feedback.

Lesson:

> Always validate the physical layer before blaming the software.

### Teaser 4: Pre-Prod Metrics

The final validation showed the metrics endpoint working with fan, tach, temperature, humidity, and Tasmota power data all exposed through `/metrics` and ready for Alloy to scrape.

---

## Next Improvements

- Replace DHT with BME280 or SHT31
- Add config-driven labels to every metric
- Add multiple Tasmota device support
- Add optional manual/automatic fan mode
- Add dashboard JSON for Grafana
- Add Ansible role for full deployment
- Add systemd hardening

---

## License

MIT
