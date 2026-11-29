# takecare-demo/platform

The demo's Git repository (spec 12 §16): what the team declares for the
scenery of `demo-apps`, served read-only by the demo's fake forge. It is
behind on purpose:

- `apps/*/deployment.yaml` declares the demo application at 0.5.0, while
  the cluster runs a newer build (drift on one image);
- `apps/billing-api/hpa.yaml` is on `autoscaling/v2beta2`, removed in
  Kubernetes 1.26: the next apply fails;
- `platform/cert-manager.yaml` pins cert-manager 1.17.4, whose line is out
  of support.
