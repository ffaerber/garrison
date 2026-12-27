# Walkthrough

How Garrison is used, step by step: one page per step, with screenshots.
alice and bob are two people of the Garrison installation at
`garrison.test`. alice has the commander make a unit `todo`, has the agents
write a todo app there and put it online, works on it on a `dev` branch,
lets bob join, and has things done on a schedule. Garrison has no example
app of its own: its agents write it, as she asks.

Every picture is from the browser test (`test/ui/ui.py`), which clicks
through the app as a person would and checks what happens, and the
installation's output is from the same run. A green full test run on main
makes them again and publishes them, with the website
(`test/vm/publish.sh`), so these pages show what the current Garrison does.

| Step | What happens |
| --- | --- |
| [1. Installation](01-installation.md) | Talos Linux and Garrison on an empty machine, from your own computer, then the setup in the browser |
| [2. Signing in](02-signing-in.md) | One account for the app and Grafana; tokens for git |
| [3. A unit](03-unit.md) | `todo`, made by asking: its config, its page, the human in the loop, a token, a secret |
| [4. An app and its stack](04-app-and-stack.md) | The coder writes the todo app alice asks for, with its build; the operator proposes its stack; alice merges; it is live |
| [5. A dev environment](05-dev-environment.md) | A branch `dev` runs as `dev-todo`; changes go there first, then to main |
| [6. The agents at work](06-agents.md) | A screenshot for the repo; the commander finds the right agent |
| [7. A second person](07-members.md) | bob joins; from then on main takes only approved changes |
| [8. Routines: agents on a schedule](08-routines.md) | "Every day at 9, …": an agent does it by itself and asks when it needs to |

## Making the pictures

The UI step of the VM test saves a screenshot of every step in
`bin/ui-shots/ui/`; `make.py` picks the ones these pages show, and puts the
install step's output into the first page:

```sh
test/vm/steps.sh ui                      # the browser test, on a test VM
python3 docs/walkthrough/make.py         # bin/ui-shots/ui -> docs/walkthrough/img/
```

`make.py` names the shots it takes in `STILLS`, by their place next to a
step's own shot, so an agent asked twice does not shift them. If the test
no longer takes a shot, `make.py` names it and writes nothing.
