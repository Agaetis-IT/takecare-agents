Changed

- The chart README's Rope section links the Guide's how-to (`docs/how-to/guide.md`) and says that people will call the Guide with `takecare guide` once the Rope's full mode is there; today only the teams' assistants call it. The chart smoke and the end-to-end tests now call a real Guide through the Rope Gateway, with tokens of a test issuer whose keys are served behind a private CA named by `caConfigMap`.
