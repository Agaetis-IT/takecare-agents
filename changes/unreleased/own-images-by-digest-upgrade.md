Upgrade note

- The images are now named by digest, kagent's agents' image and TakeCare's own. If you mirror them (`global.imageRegistry`, `kagent.registry`), copy each image's index as is before you upgrade (`crane copy`, `skopeo copy --all`): an image rebuilt, or copied one architecture at a time, has another digest, and its pods do not start.
- The upgrade restarts kagent's controller, whose configuration now names the agents' image by digest, and the controller then replaces every agent pod once, with the same image content. A run in flight when its agent's pod is replaced is interrupted: the operator starts it once more when the engine no longer knows its task, and otherwise ends it at its timeout. Upgrade when no investigation is running.
