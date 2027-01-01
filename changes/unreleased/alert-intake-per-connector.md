Fixed

- A cluster connector whose `cluster.alertTokenSecretRef` names what no Secret can be named (`a/b`, an upper case letter) is `Ready` False with the reason `AlertTokenNotAllowed` until it is corrected, and its message names the field, while the alert intake goes on for the other clusters and for the operator's own token.
- A connector whose `headersFrom` or `cluster.tls` names what no Secret can be named, or whose gateway backend the API server refuses as invalid, malformed or too large, says so in its status (`SecretMissing`, `TLSMaterialMissing` or `BackendRefused`), with no tool-set digest until it is repaired. The message names the field, never the value written in it. An error that may pass is still tried again, with the last status in place.
