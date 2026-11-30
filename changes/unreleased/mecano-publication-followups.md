Fixed

- The notification text of the Doc's, the Kiné's and the Mécano's messages, which Slack reads as mrkdwn, now escapes `&`, `<` and `>` in every line, the model's text and the names included, as the blocks already did: a `<!channel>` written by the model no longer becomes a mention in a notification. The log adapter prints the escaped text.
- One Mécano's publications run one at a time: a post still retrying and a newer maintenance, or a leader's resume and a live run, no longer post the same findings twice or mark them "(new)" wrongly, and a maintenance that ended before one already posted is not posted ("superseded by maintenance <name>").
- `takecare_proposals_total{mecano,result}` counts the propose server's outcomes, `opened`, `reused` or `refused`, read from the run's history, as spec 12 §15 says (decided by the product owner).
