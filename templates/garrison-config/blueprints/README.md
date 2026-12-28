# Blueprints

How a wish is fulfilled in Garrison, one folder each: `<name>/blueprint.yaml`, and the stacks of its ready parts in `<name>/stacks/<stack>.yaml`. `areas.yaml` lists the areas they are sorted into. Root admins change them, as everything in this repo; an installation can add its own.

What holds for every one of them is in `conventions.md` at the top of this repo, which every agent has in its prompt. A blueprint says only what is particular to it.

```yaml
areas: [media]              # of areas.yaml: where someone may look for it
for: [watch films]          # the wishes it answers, in people's words
gives: what the person will be able to do, in plain words
unit: media                 # the unit it goes in, if it has one of its own
parts:
  - name: server
    place: what it is there for; another part can take its place
    kind: ready             # ready, written or there
    software: Jellyfin      # ready: what it is
    stack: jellyfin         # ready: stacks/jellyfin.yaml of this folder
    how: what to know when setting it up
    or:                     # others that can take the place
      - { software: Plex, when: when it fits better }
  - name: page
    place: ...
    kind: written           # the agents write it
    template: web           # the app template it starts from
    brief: what it must do
    tests: [what must hold]
  - name: library
    place: ...
    kind: there             # Garrison, or the unit, has it already
    how: which, and how it is used
ask:                        # at most 3 questions that change the plan
  - { question: "...", else: what is taken if it stays open }
needs: [room, memory, a disk, a secret]
not_yet:                    # what Garrison cannot do yet
  - { what: "...", instead: the way round it }
done_when: [what a person can then do]
next: [what people often want after it]
```

The check `garrison/files` refuses a blueprint with a mistake, and a stack in it that the deployer would not take.
