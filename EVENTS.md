# bread events

`phone daemon` publishes these through breadd. It works the same without it.

## Published

| Event | Data |
|-------|------|
| `bread.phone.connected` / `.disconnected` | `{}` |
| `bread.phone.battery` | `{ level, charging }` |
| `bread.phone.control.started` / `.stopped` | `{}` |
| `bread.phone.notification` | `{ id, app, package, title, text, quiet }` |
| `bread.phone.notification.removed` | `{ id }` |
| `bread.phone.show.done` / `.dismiss.done` | `{ id }` |
| `bread.phone.show.failed` / `.dismiss.failed` | `{ id, error }` |

A notification that changes is published again with the same `id`. `quiet` means
the app asked to alert only the first time. `text` is cut at 1000 characters.

Notifications carry their full text, including messages and login codes. Any
program running as the user can read them from breadd, which also keeps the
last 1000 events in memory for replay.

Silent, ongoing and group summary notifications are never sent.

## Commands

| Command | Data | Effect |
|---------|------|--------|
| `bread.command.phone.show` | `{ id }` | Shows the notification on the desktop. Dismissing it there dismisses it on the phone. |
| `bread.command.phone.dismiss` | `{ id }` | Dismisses it on the phone. |

Nothing is shown on the desktop unless a module sends `show`. See
`examples/phone-notifications.lua`. Only the last 200 notifications can be shown.
