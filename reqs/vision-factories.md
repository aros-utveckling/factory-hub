# Vision: factories

factory-hub is where one person runs several AI software factories. Workers do the work; the human decides, and may let a project's setting take the six automatic steps. The human writes requirements together with a worker and decides on epics; tasks run on their own. Requirements and the task queue come first; the ideas below come later, each only when needed.

## Ideas for later

| Idea | Intent |
|---|---|
| Decisions and questions | A worker can ask the human a question while building. Only work that depends on the answer waits. |
| Concept image gallery | Images that workers produce (concepts, renders, screenshots) are collected per project, so the human can browse and pick. |
| Usage limits | See below. |
| MCP server for workers | Workers reach the hub through a Model Context Protocol (MCP) server, so Claude Code can call it as tools. |
| Notifications | The human is told when something needs them: work in review, a question, a failure. |

## Releases and deploys

- A release is started by the human with the button, or by the project's setting when tag and deploy is ticked; going back is only the human's. A worker does it, without AI. The hub only knows the target, version, result and log.
- A project has targets, such as a download, the home server or AWS. Each has a recipe: a script in the project's repo.
- Build first, in the box without credentials. Deploy second, on a worker that has the credentials. They never reach the hub or the box.
- A changed recipe needs the human's approval before it runs with credentials.
- Workers update themselves from a release the human or the project's setting started: signed, one worker first, and back to the old version if it fails.

## Project templates

- A template gives a new project its code, test approach, box image, allowed hosts, breakdown checklist, targets and first requirements.
- It only suggests security settings. The human approves them on the worker.

## Usage limits

- Limits belong to a Claude account, shared by every worker signed in to it. Target: 90% of the weekly limit, spread over the week.
- The server sets the policy: limits, each project's share, quiet hours, and run, drain or stop.
- The human sets the pace slack and the usage caps per worker in the hub. Local values are ignored.
- Workers report usage. A worker that loses contact finishes its run and starts nothing new.
- Limits apply only to AI work. Daily test runs use no AI and keep going.

## Leanings

- Workers always call the server. The server never calls workers, also for future features.
- One human today. Keep access as "in or out" until a second person really needs less.
- Workers are set up by hand on machines on the home network. No automatic provisioning.
- Prefer a small rule that holds over a clever one that guesses.
- Keep every decision and every run visible afterwards.
