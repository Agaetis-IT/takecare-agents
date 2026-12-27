Changed

- `takecare training` keeps a security floor for k3d (5.9.0) and Helm (4.3.3) apart from the versions the release is tested with, decided by the product owner. Below the floor, `training up` refuses to run, as before; between the floor and the version tested, it now runs and prints a warning naming that version, where it refused anything older than the pin. A floor is raised only when an advisory touches what the command does itself. The two are equal in this release, so nothing changes until a pin moves.
