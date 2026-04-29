#!/usr/bin/env python3
"""Read a DHT11/DHT22/AM2302 sensor using pigpio_dht and print JSON.

The Go exporter calls this script because DHT timing is easier to handle through
pigpio's daemon-backed Python library than through a pure Go implementation.
"""

import argparse
import json
import time
from pigpio_dht import DHT11, DHT22

parser = argparse.ArgumentParser()
parser.add_argument("--gpio", type=int, required=True, help="BCM GPIO number used for DHT data")
parser.add_argument("--type", default="DHT22", choices=["DHT11", "DHT22", "dht11", "dht22"], help="Sensor type")
parser.add_argument("--retries", type=int, default=5, help="Number of read attempts")
parser.add_argument("--delay", type=float, default=0.5, help="Delay between retries in seconds")
args = parser.parse_args()

sensor = DHT11(args.gpio) if args.type.upper() == "DHT11" else DHT22(args.gpio)

for _ in range(args.retries):
    result = sensor.read()
    if result.get("valid"):
        print(json.dumps({
            "valid": True,
            "temp_c": result["temp_c"],
            "humidity": result["humidity"],
        }))
        raise SystemExit(0)
    time.sleep(args.delay)

print(json.dumps({"valid": False}))
raise SystemExit(1)
