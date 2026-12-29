# bread events

`phone daemon` publishes these through breadd. It works the same without it.

## Published

| Event | Data |
|-------|------|
| `bread.phone.connected` / `.disconnected` | `{}` |
| `bread.phone.battery` | `{ level, charging }` |
| `bread.phone.control.started` / `.stopped` | `{}` |
| `bread.phone.notification` | `{ id, app, package, title, text, quiet, canOpen, actions }` |
| `bread.phone.notification.removed` | `{ id }` |
| `bread.phone.show.done` / `.dismiss.done` | `{ id }` |
| `bread.phone.show.failed` / `.dismiss.failed` | `{ id, error }` |

`actions` is a list of `{ i, title, reply }`, where `i` is the phone's action
index and `reply` says the action takes text. `canOpen` says tapping the
notification opens an app on the phone.

Notifications carry their full text, including messages and login codes. Any
program running as the user can read them from breadd, which also keeps the
last 1000 events in memory for replay.

Silent, ongoing and group summary notifications are never sent.

When the phone reconnects, a `notification` event is sent for each one that was
posted or changed while the link was down, and `notification.removed` for each
one that went away.

## Commands

| Command | Data | Effect |
|---------|------|--------|
| `bread.command.phone.show` | `{ id }` | Shows the notification on the desktop. Clicking it opens the app on the phone and opens the panel. Action buttons work. |
| `bread.command.phone.dismiss` | `{ id }` | Dismisses it on the phone. |
| `bread.command.phone.status` | `{}` | Emits the current connected and battery events. |
| `bread.command.phone.toggle` | `{}` | Opens or closes the panel. |

The apps switched on in the Phone app pop up by themselves. A module can show
any other notification by sending `show`. Only the last 200 notifications can be shown.
