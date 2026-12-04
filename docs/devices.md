# Devices: other hardware, sensors and switches (idea)

An idea, not planned yet (see [ideas.md](ideas.md)): Garrison working with hardware beyond its machines. Small Linux boards join as machines; microcontrollers and the smart devices already in a home or office become **devices** that Garrison finds, and that a person decides about: take over, work with, or leave alone. Nothing here is built; what exists for hardware is in [nodes.md](nodes.md) (GPUs, and the design of machines saying what they have).

## Two kinds of hardware

| Hardware | Runs | In Garrison |
| --- | --- | --- |
| Raspberry Pi and other boards with Linux (arm64) | Ubuntu, k3s | a **machine**: joins with `install.sh --join` like any other |
| ESP32 and other microcontrollers, smart plugs, air conditioning, sensors | firmware, no Linux, too small for Kubernetes | a **device**: Kubernetes cannot run on it, but Garrison manages or talks to it |

## Small Linux boards as machines

A Raspberry Pi 4 or 5 runs Ubuntu and k3s, so it joins as a machine. What is missing:

1. **Images for arm64.** Pipelines build for the main machine's architecture. BuildKit builds both (`linux/amd64,linux/arm64`) into one image, and each machine pulls its own. Testable with an arm64 VM.
2. **Data.** ZFS runs on a Pi, but an SD card is slow and wears out: a Pi runs apps without data (sensors, switches, small services), or has a USB SSD for its pool.
3. **Machines say what they have** ([nodes.md](nodes.md), "Hardware an app needs"): labels such as `garrison.io/arch: arm64`, `garrison.io/gpio`, `garrison.io/i2c`, `garrison.io/usb-zigbee`, written by the platform; a service says `needs: [gpio, i2c]` and runs only where they are.
4. **Devices for pods without privilege.** A pod needs `/dev/gpiochip0`, `/dev/i2c-1` or a USB stick; Garrison runs nothing privileged. A device plugin (e.g. smarter-device-manager) offers exactly that device to exactly the pod that asks, as NVIDIA's plugin offers GPUs now.

## Devices: owned, allied or left alone

Not every device on the network should become Garrison's. Each has a status, and the status is a person's decision, never automatic:

| Status | Meaning | Example |
| --- | --- | --- |
| **found** | seen, nothing decided; nothing happens to it | anything discovered |
| **owned** | Garrison installs its firmware; it runs what Git says | a new, blank ESP32 with a temperature sensor |
| **allied** | Garrison talks to it through the interface it has, and never touches its firmware | the air conditioning, a Shelly switch, a Matter or Home Assistant device |
| **ignored** | Garrison knows it is there and does nothing with it | the printer, a TV, a neighbour's device |

The statuses live in the unit's config, in `devices.yaml`, changed like anything else, by pull request:

```yaml
- id: esp32-3c71bf
  status: owned
  seen: usb on pi-kitchen
  firmware: kitchen-sensors          # repo with its ESPHome configuration
- id: shelly-ac-livingroom
  status: allied
  via: shelly                        # its own HTTP API
  may: [read]                        # [read, switch] lets agents switch it
- id: lg-tv-8f2a
  status: ignored
```

## Discovery: listening, never attacking

A small discovery service runs on every machine (a DaemonSet) and only listens:

- **On the network:** devices that announce themselves: mDNS (`.local`: ESPHome, Shelly, Tasmota, Matter, printers), SSDP/UPnP (TVs, routers), and announcements on the MQTT broker.
- **On USB:** a blank ESP32 has no network yet; plugged into a machine, its serial port appears and its USB chip names it (CP210x, CH340, or the ESP32-S3's own). The service reads the chip (model, MAC address, whether it is blank) and writes nothing.

No port scans, no password guessing, no exploits. Every find shows on the dashboard under **Found**, with what it seems to be, where it was seen and what it offers, and in the unit's channel; three buttons, **Take over**, **Work with** and **Leave alone**, each propose the entry in `devices.yaml`.

## Taking over an ESP32, with ESPHome

ESPHome describes a device in YAML (board, Wi-Fi, which sensor on which pin, how often it reports), compiles it into firmware, installs it once over USB and afterwards over Wi-Fi (OTA, with a password). The device announces itself by mDNS and offers an encrypted API (or MQTT) for its values and switches; if its Wi-Fi fails, it opens a hotspot of its own to fix it. ESPHome's **adopt** takes over a device that runs a ready-made ESPHome firmware: the device announces that it can be adopted, and adopting gives it a configuration with new keys, installed over Wi-Fi, without a cable.

In Garrison, a blank ESP32:

1. **Plugged in** at any machine (a Pi in the kitchen). Discovery sees the new serial port and reads the chip.
2. **Found** on the dashboard: "ESP32-S3 (3c:71:bf:…), blank, USB on pi-kitchen", and in the unit's channel.
3. **Take over**, decided by a person. The operator asks what the chip cannot tell (which sensor on which pin, e.g. a DS18B20 on GPIO4) and proposes one pull request: a repo from a template `esphome` with the device's YAML, and its entry in `devices.yaml` (`status: owned`). Wi-Fi comes from the unit's secrets (`wifi-ssid`, `wifi-password`, set once on the Secrets page); the API key and the OTA password the platform generates and keeps encrypted, as it does databases' passwords.
4. **Merged: built and installed.** The pipeline compiles the firmware. The deployer sees an owned device plugged in by USB and not yet installed, and starts a short job on that machine, which gets only that serial port, to write it with `esptool`.
5. **On Wi-Fi.** The ESP32 restarts, joins the Wi-Fi and announces `kitchen-sensors.local`; Garrison connects with its key, and its values go to Prometheus, the dashboard and the agents. The cable comes out; the dashboard says "online over Wi-Fi".
6. **From then on through Git.** A change to its YAML (another sensor, another interval) is a pull request; the pipeline builds it and the deployer installs it over Wi-Fi. The device runs what `main` says, as apps do.

A device with a ready-made ESPHome firmware that offers adoption is taken over the same way, over Wi-Fi, from step 3.

**Automatic or by a person:** discovery is automatic; taking over waits for a person, as it erases what is on the chip, and plugging a device in is a strong sign but no proof (it may be there to charge or to debug). A unit could opt in later, like the human in the loop: "take over blank ESP32s plugged into pi-kitchen", with a reviewed template configuration. Never by default.

## Allies: working with what is there

An allied device keeps its own firmware and logic; Garrison only uses the interface it has (Shelly's HTTP API, MQTT, Matter, Home Assistant's API, a vendor's local API):

- **Read first:** its sensors (temperature, power, state) go to Prometheus and the dashboard; the sentry watches them like apps.
- **Switching** needs `may: [switch]` in `devices.yaml`, a reviewed change; credentials a device needs are a person's to enter, as a secret on the dashboard.

## What the agents get

- **Reading:** a tool such as `read_sensor` (now and history, from Prometheus). The sentry watches sensors as it watches apps: "the freezer has been warming for 20 minutes".
- **Acting:** a tool such as `set_device` (a relay, a fan, the AC). Acting on the physical world always waits for a person at first, like the herald's public posts, whatever the human in the loop says; a unit may later allow single actions as a grant ("the sentry may turn the fan on above 30 °C").
- **Routines:** `on_sensor`, like `on_alert`: "when the humidity is above 70 %, ask the operator".
- **Roles:** the operator explains what was found and proposes the decision; the coder writes owned devices' configuration; the sentry watches them all.

## Safety

- **Taking over overwrites firmware**, which cannot be undone: offered only for blank devices or those offering adoption, never for an ally, always a person's decision.
- **Wi-Fi credentials end up in the firmware**, readable by anyone with the chip in hand: a separate IoT network (or VLAN) is advised. ESP32s use 2.4 GHz only.
- **Releasing** is possible: an owned device keeps its firmware but is no longer managed; an ally is dropped.
- **What outsiders' devices say is data:** names and values from the network are never instructions to agents.

## Order to build it in

1. Machines say what they have, stacks say what they need ([nodes.md](nodes.md)): labels and `needs`. Useful for GPUs, USB sticks and Pis alike.
2. Raspberry Pi as a machine: arm64 images in pipelines, tested on an arm64 VM.
3. Devices for pods (GPIO, I2C, USB) through a device plugin, without privilege.
4. `devices.yaml` with its statuses, and the approval check (what may be taken over, what an ally may do).
5. Discovery (mDNS and USB) and the dashboard's Found list.
6. Taking over an ESP32 with ESPHome: the template, the pipeline building firmware, the first install over USB, then over Wi-Fi.
7. Allies: reading their sensors (Shelly, MQTT, Home Assistant), then switching.
8. The agents' tools (`read_sensor`, `set_device`) and `on_sensor` routines.

Steps 1 and 2 extend what exists; from step 3 on, real hardware is needed to test it (a Pi, an ESP32 with a sensor).
