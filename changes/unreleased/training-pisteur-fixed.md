Fixed

- `takecare training` is stricter with its own files and with what the cluster answers. A state directory others can write in is closed to them before its cache is emptied, and the message sends you to `takecare training up`. Lock files are never opened through a link, a Docker socket whose link leads nowhere is refused, and redirects from the cluster are refused. Two terminals that ask for a maintenance or a survey at once get one run.
- A text from the cluster shown on one line can no longer be padded with spaces or line breaks to look like a line of the command's own.
- `takecare training verdict --review-value` judges a `Completed` review only, `takecare training survey --new` exits with code 1 when its survey ended without completing, and `takecare training survey` shows only the proposals that belong to the survey it names.
