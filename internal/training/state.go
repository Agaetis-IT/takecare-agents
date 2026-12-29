// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package training

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
)

// goosWindows is Windows as runtime.GOOS names it.
const goosWindows = "windows"

// DefaultName is the training cluster's name unless --name changes it.
const DefaultName = "takecare-training"

// OwnerLabel is the container label k3d puts on every node of a cluster
// the command created (--runtime-label), set to its record's token. A
// cluster whose nodes do not all carry the recorded token is not ours.
const OwnerLabel = "takecare.agaetis.fr/training"

// namePattern is a k3d cluster name the command accepts: lower case,
// digits and dashes, at most 32 characters (a k3d node is
// k3d-<name>-server-0, which must stay a valid host name).
var namePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,30}[a-z0-9])?$`)

// CheckName refuses a cluster name k3d or the state directory would not
// take as is.
func CheckName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("--name %q: lower case letters, digits and dashes, at most 32 characters", name)
	}
	return nil
}

// Record is what the command keeps of a cluster it created, in
// <state>/<name>/record.json: nothing secret.
type Record struct {
	Name string `json:"name"`
	// Token is the value of OwnerLabel on the cluster's nodes.
	Token string `json:"token"`
	// CADigest is the SHA-256 digest of the cluster's CA certificate (its
	// DER bytes), taken from the kubeconfig k3d gives right after the
	// cluster's creation. A record made by an earlier version has none.
	CADigest string `json:"caDigest,omitempty"`
	// Endpoint is the local Docker endpoint the cluster was created on, its
	// socket's links resolved. A record made by an earlier version has none.
	Endpoint string `json:"endpoint,omitempty"`
	// DemoInstalled: an up reached the end, the demo Ready.
	DemoInstalled bool `json:"demoInstalled,omitempty"`
	// Charts are the OCI digests of the charts installed, by chart.
	Charts map[string]string `json:"charts,omitempty"`
}

// StateBase is the directory every training cluster's state lives under:
// $XDG_STATE_HOME/takecare/training, ~/.local/state/takecare/training on
// Linux without it, and the user's configuration directory on macOS and
// Windows (~/Library/Application Support, %AppData%), which Go names and
// where an application keeps its state on those systems.
func StateBase(getenv func(string) string) (string, error) {
	if d := getenv("XDG_STATE_HOME"); d != "" {
		if !filepath.IsAbs(d) {
			return "", fmt.Errorf("XDG_STATE_HOME must be an absolute path, got %q", d)
		}
		return filepath.Join(d, "takecare", "training"), nil
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != goosWindows {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "state", "takecare", "training"), nil
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "takecare", "training"), nil
}

// dir is the state directory of one cluster.
func (t *Trainer) dir() string { return filepath.Join(t.StateBase, t.Name) }

// checkDir refuses a state directory that is there and is not a real
// directory: through a link, the command would change or delete files that
// are not its own. It looks at that directory only, not at its parents.
// When private is set, it refuses one others may open too.
func (t *Trainer) checkDir(private bool) error {
	fi, err := os.Lstat(t.dir())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return refuse(checkRecord, "read the state directory: %w", err)
	case !fi.IsDir():
		return refuse(checkRecord, "the state directory %s is a link or a file, not a directory: nothing done; remove or rename it yourself", t.dir())
	case private && writableByOthers(fi):
		// chmod alone would leave the cache another user may have changed.
		return refuse(checkRecord, "others can write in the state directory %s: run %s, which empties its cache and makes it yours only again", t.dir(), t.command("up"))
	case private && openToOthers(fi):
		return refuse(checkRecord, "the state directory %s is open to others: chmod 700 %s", t.dir(), shellQuote(t.dir()))
	}
	return nil
}

// openToOthers tells whether the mode lets the file's group or others in.
// Windows has access control lists instead, which up sets.
func openToOthers(fi fs.FileInfo) bool {
	return runtime.GOOS != goosWindows && fi.Mode().Perm()&0o077 != 0
}

// writableByOthers tells whether the mode lets the file's group or others
// write.
func writableByOthers(fi fs.FileInfo) bool {
	return runtime.GOOS != goosWindows && fi.Mode().Perm()&0o022 != 0
}

// The state directory's files.
const (
	recordFile     = "record.json"
	kubeconfigFile = "kubeconfig"
)

// Kubeconfig is the training cluster's own kubeconfig: the only one any
// training command reads, or hands to Helm in a copy of its own.
func (t *Trainer) Kubeconfig() string { return filepath.Join(t.dir(), kubeconfigFile) }

func (t *Trainer) recordPath() string { return filepath.Join(t.dir(), recordFile) }

// errNoRecord: no cluster of that name was created by the command.
var errNoRecord = errors.New("no record")

func (t *Trainer) loadRecord() (*Record, error) {
	b, err := os.ReadFile(t.recordPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoRecord
	}
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("read %s: %w", t.recordPath(), err)
	}
	if r.Name != t.Name || r.Token == "" {
		return nil, fmt.Errorf("%s does not record the cluster %s", t.recordPath(), t.Name)
	}
	return &r, nil
}

func (t *Trainer) saveRecord(ctx context.Context, r *Record) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return t.writeState(ctx, recordFile, append(b, '\n'))
}

func newToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
