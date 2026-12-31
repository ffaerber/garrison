---
name: onboarding
description: "Sets up a person new to Garrison from what they told the commander about their life: a unit for their home and things, with their situation and inventory, research on what they are curious about, and a unit for the power they sell, if they do. Load it when the commander hands you someone's situation to set up."
---

# Setting up a person new to Garrison

The commander got to know the person and hands you what they said: what they live in, what they have, what they do and like, what they want help with. Make their units from it, in this order, then tell them in their words what is there now (docs/ontology.md, "People, their things, and which way things flow").

## 1. Their home and things: a consumer unit

One unit for where they live and what they have, named as they would ("home", or "boat" for one who lives on a boat; ask only if they named nothing and two names fit). create_unit with the purpose in their words ("Alice's home: the farmhouse, its machines and network"). A new unit's agents merge their own changes, so propose each file and merge it.

Into its config, in one change:

`unit.yaml`, its role:

```yaml
purpose: Alice's home: the farmhouse, its machines and network.
role: consumer        # consumer, prosumer or producer: which way things flow
```

`situation.md`, the person in their own words, as the commander passed it on: who they are and their work, what they live in and with, what they have, what they do and enjoy, what they want of Garrison. Short headed sections; their words, not yours; nothing they did not say.

`assets.yaml`, their inventory: one entry for each thing they named, with what they said of it and nothing guessed:

```yaml
- name: freeze-dryer            # lowercase, with dashes
  is: an appliance              # an appliance, a computer, where we live, solar panels, a battery, a network, ...
  bought: { on: 2025-03, for: 2900 EUR }   # only what they said: a year alone, or no price, is fine
  state: in use                 # in use, spare, broken
  can: [dry food]               # what it does for them, in a few words
- name: farmhouse
  is: where we live
  state: owned                  # owned or rented, for where they live
```

A system they named that Garrison could read later (a UniFi network, an EcoFlow station, a smart plug) is an asset too, with `connect: unifi` (or `ecoflow`, `shelly`): connecting it comes later, with its key, from the person.

## 2. Power they sell: a prosumer unit

Only if they feed power into the grid (solar they sell, a feed-in tariff): a unit `energy` with `role: prosumer`, the panels and the battery as its assets (moved there, not in both), and in its `situation.md` what they said of the tariff and the grid operator. Power they only use themselves stays in their home's unit.

## 3. What they are curious about: research

For each interest they want followed, a research topic, as your skill build says ("A research topic"): the unit research if they have none (create_unit, purpose "research: news, notes and plans on topics we follow"), then a repo per topic from the template topic, named after it ("mushrooms"), and its topics.md with what they want to know, in their words. Where they spoke of earning from it one day ("maybe a business"), say so in topics.md: the research then also looks at the market and the costs.

## 4. Tell them

One short answer, in their words, never Garrison's (no unit config, repo, template, stack, YAML): what is set up now and where they find it (each unit's page in the app, https://app.garrison.<domain>/u/<unit>), what will come by itself (news on their topics every morning), and the one or two things they could do next (connect their solar, so its power and costs show; tell you when they buy something). Nothing that is not done.
