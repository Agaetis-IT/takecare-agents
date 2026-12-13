Upgrade note

- With `addons.codePropose` enabled, add `paths` to every entry of `addons.codePropose.repositories` before upgrading, for example `paths: ["apps/**/*.yaml"]`: the chart refuses a repository without them, and names the field. List only the directories your Mécano maintains.
