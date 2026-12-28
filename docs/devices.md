# Devices: other hardware, sensors and switches (idea)

An idea, not planned yet (see [ideas.md](ideas.md)): Garrison working with hardware beyond its machines, and with the systems already in a home or office that have an API of their own (the network, the power). Small Linux boards join as machines; microcontrollers and the smart devices already in a home or office become **devices** that Garrison finds, and that a person decides about: take over, work with, or leave alone. Nothing here is built; what exists for hardware is in [nodes.md](nodes.md) (GPUs, and the design of machines saying what they have).

## Two kinds of hardware

| Hardware | Runs | In Garrison |
| --- | --- | --- |
| Raspberry Pi and other small boards (arm64) | Talos Linux | a **machine**: joins like any other ([nodes.md](nodes.md)) |
| ESP32 and other microcontrollers, smart plugs, air conditioning, sensors | firmware, no Linux, too small for Kubernetes | a **device**: Kubernetes cannot run on it, but Garrison manages or talks to it |

## Small Linux boards as machines

Talos runs on a Raspberry Pi 4 (an image of its own from its Image Factory), so it could join as a machine. What is missing:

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
| **allied** | Garrison talks to it through the interface it has, and never touches its firmware | the air conditioning, a Shelly switch, a Matter or Home Assistant device, a label printer for a shop's parcels (ideas.md, "Selling") |
| **ignored** | Garrison knows it is there and does nothing with it | a TV, a neighbour's device, a printer nobody needs Garrison to use |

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

No port scans, no password guessing, no exploits. Every find shows on the dashboard under **Found**, with what it seems to be, where it was seen and what it offers, and in the unit's feed; three buttons, **Take over**, **Work with** and **Leave alone**, each propose the entry in `devices.yaml`.

## Taking over an ESP32, with ESPHome

ESPHome describes a device in YAML (board, Wi-Fi, which sensor on which pin, how often it reports), compiles it into firmware, installs it once over USB and afterwards over Wi-Fi (OTA, with a password). The device announces itself by mDNS and offers an encrypted API (or MQTT) for its values and switches; if its Wi-Fi fails, it opens a hotspot of its own to fix it. ESPHome's **adopt** takes over a device that runs a ready-made ESPHome firmware: the device announces that it can be adopted, and adopting gives it a configuration with new keys, installed over Wi-Fi, without a cable.

In Garrison, a blank ESP32:

1. **Plugged in** at any machine (a Pi in the kitchen). Discovery sees the new serial port and reads the chip.
2. **Found** on the dashboard: "ESP32-S3 (3c:71:bf:…), blank, USB on pi-kitchen", and in the unit's feed.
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

## Connections: systems with an API of their own

Some of what a home or office runs is not one device but a system with its own API: the network (a UniFi controller: access points, switches, every client, the traffic), the power (an EcoFlow account: solar panels, batteries, what each output draws), Home Assistant, a weather station's service. Garrison does not take these over or speak to their devices one by one; it **connects** to the system, reads what it says, and puts it where agents and people already look.

A **connection** is one of Garrison's words (docs/ontology.md, "The words"): a link to a system outside Garrison that it reads from and, only where people allow it, acts on. Like artifacts and web apps it has a kind, the recipe for one sort of system:

```yaml
# garrison/config/kinds/unifi.yaml
name: unifi
is: connection
about: A UniFi network: its access points and switches, every client on it, and the traffic.
words: [network, wifi, wi-fi, unifi, router, access point, who is online]
reads:
  exporter: ghcr.io/unpoller/unpoller:v2.x      # turns the controller's API into Prometheus metrics; pinned
  needs:
    address: the controller's address, e.g. https://192.168.1.1
    secret: a read-only API key, made in the controller (Settings, Integrations)
  reaches: [address]                             # the only place it may connect to
  means: |                                       # for the agents, in plain words
    unifi_device_*: each access point and switch: up, load, clients, traffic.
    unifi_client_*: each client: which device it is on, signal, traffic.
may: [read]                                      # acting (block a client, restart an AP) is not offered
```

```yaml
# garrison/config/kinds/ecoflow.yaml
name: ecoflow
is: connection
about: EcoFlow power stations and panels: solar input, battery, what each output draws.
words: [solar, solar panels, battery, power station, ecoflow, how much power]
reads:
  exporter: ghcr.io/tess1o/go-ecoflow-exporter:<version>   # EcoFlow's open API, REST and MQTT
  needs:
    devices: the serial numbers to read
    secret: an access key and a secret key from EcoFlow's developer site
  reaches: [api.ecoflow.com, api-e.ecoflow.com]  # EcoFlow's cloud: the open API is not local
  means: |
    solar input watts, battery level, AC and DC output watts, each per device.
may: [read]                                      # switching outputs: later, by a person's grant
```

**In a unit**, a connection is an entry in its config, `connections.yaml`, changed by pull request like everything else:

```yaml
- name: home-network
  kind: unifi
  address: https://192.168.1.1
  secret: unifi-key              # set on the Secrets page; never in Git
- name: power
  kind: ecoflow
  devices: [R331ZEB4ZE...]
  secret: ecoflow-keys
```

- **The deployer runs the kind's exporter** as a small stack of the unit, with the secret, and a NetworkPolicy that lets it reach only the kind's `reaches`: the controller's address, or EcoFlow's API. Prometheus scrapes it, labelled with the unit and the connection's name; Grafana gets the kind's dashboard (UnPoller's and EcoFlow's exist).
- **unit.md says what the unit is connected to**, and what each gives, from the kind's `means`: "home-network (UniFi): the network, its access points and clients; power (EcoFlow): solar, battery, outputs". So the agents know it is there and how to ask, with the tool they have (`query_metrics`), without a tool per vendor.
- **The dictionary resolves it**: "how is the wifi?", "who is online?", "how much did the panels make today?" find the connection whose kind has those words, as "a page for the fair" finds `page`. "Connect our EcoFlow" starts the kind's recipe: the operator asks for what `needs` lists, in plain words, and proposes the entry; the key goes in as a secret, by the person, never through the chat.
- **Read only, unless people decide otherwise**: a kind offers only reading unless it says what it may do, and acting (switching an output, blocking a client) waits for a person, as for allied devices (above). A key made read-only in the vendor's own settings is asked for where the vendor has one.
- **What comes back is data**: names and values from the network and the vendor's cloud are never instructions to agents.
- **Some systems are only in the vendor's cloud** (EcoFlow's open API is): reading them sends the key to the vendor and the readings come from there; the kind says so (`reaches`), and unit.md shows it.

## Energy: what a freeze dryer's batch cost

With power connected, Garrison can answer what a person actually wants to know: *what did that batch cost?* Three things are needed: what the machine drew, where the power came from, and what power costs.

1. **What the machine draws**, measured where it is plugged in:
   - on an output of the EcoFlow station: that output's watts come with the connection;
   - else a smart plug that meters, as an allied device (a Shelly Plug: its own local API, read only), rated for the dryer's current;
   - or the machine's own API, if it has one (then its kind gives the batch's start and end as well).

   The machine is named in the unit: `- {name: freeze-dryer, kind: appliance, measured: power/ac-out-1}` (or `plug: shelly-dryer`).
2. **Where the power came from**: the solar input and the battery from the EcoFlow connection, the grid for the rest. Prometheus keeps rules that turn watts into energy (kWh), every five minutes, kept for years (a recording rule is small: a year of it is a few megabytes), so a batch from last spring can still be priced.
3. **What power costs**, in the unit's config, `energy.yaml`: the price of a kWh from the grid (with times of day, if the tariff has them), and what a kWh fed in earns; solar used yourself costs what it would have earned.

**A batch** is an event in the unit's feed (`kind: batch`), with its start and end: from the machine's API where it has one, else from its power (above 300 W for ten minutes starts one; below 50 W for half an hour ends it), or said by a person ("I started a batch of strawberries"). When one ends, a routine computes it, in code and not by an agent, from Prometheus:

| | how |
| --- | --- |
| energy | the dryer's watts integrated over the batch: kWh |
| of which solar | at each moment, the part of the dryer's draw the panels and the battery covered |
| from the grid | the rest |
| cost | grid kWh at the tariff of the time it was drawn, plus solar kWh at what it would have earned |

The results go into an artifact: a `table` of batches (date, hours, kWh, solar share, cost, and what the person says was in it), which follows the dryer and adds a row per batch. People read it; the research topic on freeze dryers follows it too, so its plan ("is this a business?") reckons with the real cost of a batch at home, not a maker's figure. The agents answer from it: "the strawberries on Tuesday took 21 hours and 14.2 kWh, 60 % of it solar; the grid part cost 1.71 €".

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

**Connections and energy**, apart from the steps above (they need no hardware of Garrison's own, only the systems there are):

1. `connections.yaml`, the kind `unifi` (UnPoller), its stack with only the controller reachable, Prometheus scraping it, unit.md's Connections. Testable on a VM with a recorded controller (a fake API answering as UniFi's does).
2. The kind `ecoflow`, and a Shelly plug as an allied device, read only.
3. `energy.yaml`, the recording rules for energy, and a longer retention for them.
4. Appliances and batches: detected from power, an event in the feed, the routine that prices a batch, the table artifact.
5. The dictionary's words for connections, and the operator's recipe to connect one.
