Changed

- The chart README's Rope section links the Guide's how-to (`docs/how-to/guide.md`) and says that people will call the Guide with `takecare guide` once the Rope's full mode is there; today only the teams' assistants call it. The chart smoke and the end-to-end tests now call a real Guide through the Rope Gateway, with tokens of a test issuer whose keys are served behind a private CA named by `caConfigMap`.
- The chart README says who fetches an issuer's keys: agentgateway's controller, in `takecare-system`, not the Rope's proxy. Allow that controller's pod DNS and TCP to your identity provider's JWKS host and port: the chart puts no egress policy on it, and `rope.jwksEgress` opens the proxy's egress, not the fetch's.
