Upgrade note

- A cluster connector whose `cluster.alertTokenSecretRef` holds a name with an upper case letter or an underscore, which no Secret can have, was `Ready` while its cluster's alerts were refused. After the upgrade it is `Ready` False (`AlertTokenNotAllowed`) until the name is corrected. Correct it, or remove the reference, before upgrading. This lists the names: `kubectl get takecareconnectors -n takecare-system -o custom-columns=CONNECTOR:.metadata.name,SECRET:.spec.cluster.alertTokenSecretRef.name`.
