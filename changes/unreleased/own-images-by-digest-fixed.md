Fixed

- With `global.imageRegistry` set to a registry with a path (`registry.example/team`), the `takecare` chart named its own add-on images with that path twice (`registry.example/team/team/takecare-agents-mcp-map`), an image that does not exist. Every own image is now named `<global.imageRegistry>/takecare-agents-<image>`, as the operator's already was.
