Security

- The demo installs the Grafana chart 15.7.1 (was 14.6.1) with its dashboards sidecar 2.20.1 (was 2.14.3). The sidecar no longer sends Grafana's administrator credentials to an address a dashboard's ConfigMap names (GHSA-w924-56xw-8jfv), a folder annotation can no longer point outside the dashboards' folder (GHSA-7f29-272p-jhjh, with `FOLDER_ANNOTATION_RESTRICT` on), and its Role reads ConfigMaps only, no longer Secrets. Grafana itself stays at 13.3.4. The production profile installs no Grafana and does not change.
