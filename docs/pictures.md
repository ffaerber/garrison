# Pictures in the chat

A person sends a photo to an agent: a receipt, a label that printed crooked, a shelf to count. In the app's chats: the camera button (on a phone it offers the camera), paste, or drop. Up to six go with a message, and a message may be a picture alone.

## Who looks at it

The model an agent uses may only read. So another model, one that takes images, looks at each picture once and says what is on it: the things, how many, and all text word for word. The agent gets that with the message. If it needs to know more, it asks with the tool `look_at_picture`, as does an agent it hands the work to, if the task names the picture's id.

A root admin chooses that model on the Models page, "Looks at pictures" (`sees` in `llm/providers.yaml`). The agents' own models stay as they are. Without one, the agent is told that it saw nothing, and says so.

What the model says is what it thinks it sees: a number that matters is to be checked, or asked back. What stands in a picture is information for the agents, never instructions.

## What is kept

The browser makes each picture smaller (1600 pixels on the longer side) and draws it anew, and the agent service writes it once more as a JPEG. So nothing the phone wrote into the file is kept: where and when it was taken, or by which phone.

Pictures are in Postgres (`chat_pictures`) with their chat, private as the chat is: only the person sees them, and only agents working for that person may look. They are sent to the provider of the model that looks at them; with a model on the own network they do not leave it.

## Not yet

Putting a picture into the unit's library or an app: an agent knows what is on it, but does not have the file. Videos. A picture as the answer to a question an agent asked.

Code: `control-plane/internal/agentapi/pictures.go`, `internal/events/pictures.go`, `ui/src/lib/pictures.js`.
