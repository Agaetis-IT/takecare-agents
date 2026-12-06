Security

- The operator, the `takecare` command and our MCP servers are built with Go 1.27.4 (was 1.27.1), which fixes the standard library vulnerabilities govulncheck found reachable from our code: GO-2026-6599 and GO-2026-6600 (`html/template`), GO-2026-6603, GO-2026-6605, GO-2026-6610, GO-2026-6611, GO-2026-6612, GO-2026-6613, GO-2026-6617 and GO-2026-6859 (`net/http`), GO-2026-6604 (`os`, Windows only), GO-2026-6607 (`crypto/tls`), GO-2026-6608 (`net/textproto`, `mime/multipart`) and GO-2026-6809 (`crypto/x509`). govulncheck v1.10.0 finds none reachable at Go 1.27.4.
