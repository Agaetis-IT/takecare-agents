// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/agaetis-it/takecare-agents/internal/training"
)

// The settings files (spec 13 §3.7), the way kubectl finds its
// kubeconfig: the process environment first, then the file --env-file or
// TAKECARE_ENV_FILE names, then the user's file. A .env in the current
// directory is not read. Only TAKECARE_ keys are read; the files are never written,
// and their values never reach the environment of a binary the command
// runs, a log or the screen.
const (
	// envFileEnv names a settings file, as KUBECONFIG names a kubeconfig.
	envFileEnv = "TAKECARE_ENV_FILE"
	// accessibleEnv turns --accessible on.
	accessibleEnvKey = "TAKECARE_ACCESSIBLE"
	settingPrefix    = "TAKECARE_"
	// maxSettingsFile bounds what is read of one file.
	maxSettingsFile = 1 << 20
	// privateMode is the widest mode of a file that holds the model key.
	privateMode = 0o600
)

// The kinds of settings files, highest precedence first.
const (
	kindFlag = "--env-file"
	kindEnv  = envFileEnv
	kindUser = "user file"
	// fromEnvironment is the source of a setting the process's environment
	// holds.
	fromEnvironment = "environment"
)

// knownSettings are the settings the command reads.
var knownSettings = []string{training.ModelKeyEnv, accessibleEnvKey, guideTokenEnv}

// settingsFile is one settings file the command looked for.
type settingsFile struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	// Found is false for an optional file that does not exist.
	Found bool `json:"found"`
	// Warning is set when the file is open beyond its owner.
	Warning string `json:"warning,omitempty"`
	values  map[string]string
	// ignored are the lines holding a setting read from the environment
	// only (envOnlySettings).
	ignored []ignoredLine
}

// ignoredLine is a settings file line the command does not read.
type ignoredLine struct {
	line int
	key  string
}

// settings are the files read, highest precedence first.
type settings struct{ files []settingsFile }

// value is a setting's value in the files and the file it came from; an
// empty value counts as unset.
func (s *settings) value(key string) (string, *settingsFile) {
	if s == nil {
		return "", nil
	}
	for i := range s.files {
		if v := s.files[i].values[key]; v != "" {
			return v, &s.files[i]
		}
	}
	return "", nil
}

// registerEnvFile adds --env-file to the flags of a command that reads
// settings.
func registerEnvFile(flags *flag.FlagSet, path *string) {
	flags.StringVar(path, "env-file", "", "a settings file, read before the user's file (also "+envFileEnv+")")
}

// readSettings reads the settings files once, for a command that reads
// settings, and prints their warnings on stderr. flagPath is --env-file.
func (a *app) readSettings(flagPath string) error {
	s := &settings{}
	kind, named := kindFlag, flagPath
	if named == "" {
		kind, named = kindEnv, a.env(envFileEnv)
	}
	if named != "" {
		f, err := readSettingsFile(kind, named, true)
		if err != nil {
			return err
		}
		s.files = append(s.files, f)
	}
	if dir := a.userConfigDir(); dir != "" {
		f, err := readSettingsFile(kindUser, filepath.Join(dir, "takecare", "env"), false)
		if err != nil {
			return err
		}
		s.files = append(s.files, f)
	}
	for _, f := range s.files {
		if f.Warning != "" {
			_, _ = fmt.Fprintf(a.stderr, "takecare: warning: %s\n", f.Warning)
		}
		for _, l := range f.ignored {
			_, _ = fmt.Fprintf(a.stderr, "takecare: warning: settings file %s, line %d: %s is read from the environment only: the line is ignored\n",
				f.Path, l.line, l.key)
		}
	}
	a.settings = s
	return nil
}

// setting is a setting's value: the process environment's, else the
// settings files'. An empty value counts as unset.
func (a *app) setting(key string) string {
	if v := a.env(key); v != "" {
		return v
	}
	v, _ := a.settings.value(key)
	return v
}

// userConfigDir is the directory of the user's settings file:
// $XDG_CONFIG_HOME, else the user's configuration directory as Go names
// it (~/.config on Linux, ~/Library/Application Support on macOS,
// %AppData% on Windows), read through a.env. Empty when none is known.
func (a *app) userConfigDir() string {
	if d := a.env("XDG_CONFIG_HOME"); filepath.IsAbs(d) {
		return d
	}
	switch runtime.GOOS {
	case "windows":
		return a.env("AppData")
	case "darwin":
		if h := a.env("HOME"); h != "" {
			return filepath.Join(h, "Library", "Application Support")
		}
	default:
		if h := a.env("HOME"); h != "" {
			return filepath.Join(h, ".config")
		}
	}
	return ""
}

// readSettingsFile reads one settings file. A missing file is no error
// unless required. A file holding the model key must not be open beyond
// its owner; another one is read with a warning.
func readSettingsFile(kind, path string, required bool) (settingsFile, error) {
	f := settingsFile{Kind: kind, Path: path}
	file, err := os.Open(path) // #nosec G304 -- a settings file the person names or the documented defaults
	if errors.Is(err, fs.ErrNotExist) && !required {
		return f, nil
	}
	if err != nil {
		return f, fmt.Errorf("settings file %s (%s): %w", path, kind, err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return f, fmt.Errorf("settings file %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return f, fmt.Errorf("settings file %s: not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSettingsFile+1))
	if err != nil {
		return f, fmt.Errorf("settings file %s: %w", path, err)
	}
	if len(data) > maxSettingsFile {
		return f, fmt.Errorf("settings file %s: larger than %d bytes", path, maxSettingsFile)
	}
	if f.values, f.ignored, err = parseSettingsLines(string(data)); err != nil {
		return f, fmt.Errorf("settings file %s: %w", path, err)
	}
	f.Found = true
	if mode := info.Mode().Perm(); runtime.GOOS != "windows" && mode&^privateMode != 0 {
		if f.values[training.ModelKeyEnv] != "" {
			return f, fmt.Errorf("settings file %s holds %s and its mode %04o is wider than %04o: run chmod 600 %s",
				path, training.ModelKeyEnv, mode, privateMode, path)
		}
		if len(f.values) > 0 {
			f.Warning = fmt.Sprintf("settings file %s: its mode %04o is wider than %04o: run chmod 600 %s", path, mode, privateMode, path)
		}
	}
	return f, nil
}

// parseSettings reads KEY=value lines: blank lines and # comments are
// skipped, an "export " prefix is allowed, a value may be quoted with " or
// ' (taken as written, no escape), and an unquoted value ends at a # that
// follows a space. Only TAKECARE_ keys are kept; every other line is
// ignored. Nothing is expanded and nothing is run. An error names the
// line, never its value.
func parseSettings(data string) (map[string]string, error) {
	values, _, err := parseSettingsLines(data)
	return values, err
}

// parseSettingsLines is parseSettings, with the lines it ignored because
// their setting is read from the environment only: such a line is skipped
// before its value is read, whatever it holds.
func parseSettingsLines(data string) (map[string]string, []ignoredLine, error) {
	values := map[string]string{}
	var ignored []ignoredLine
	sc := bufio.NewScanner(strings.NewReader(data))
	sc.Buffer(make([]byte, 0, 4096), maxSettingsFile)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "export"); ok && rest != "" && (rest[0] == ' ' || rest[0] == '\t') {
			line = strings.TrimSpace(rest)
		}
		key, raw, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !strings.HasPrefix(key, settingPrefix) {
			continue
		}
		if slices.Contains(envOnlySettings, key) {
			ignored = append(ignored, ignoredLine{line: n, key: key})
			continue
		}
		if !ok || !validSettingKey(key) {
			return nil, nil, fmt.Errorf("line %d: not a TAKECARE_NAME=value line", n)
		}
		v, err := settingValue(strings.TrimSpace(raw))
		if err != nil {
			return nil, nil, fmt.Errorf("line %d: %s: %w", n, key, err)
		}
		if v == "" {
			delete(values, key)
			continue
		}
		values[key] = v
	}
	if err := sc.Err(); err != nil {
		return nil, nil, err
	}
	return values, ignored, nil
}

// validSettingKey: TAKECARE_ then upper-case letters, digits and _.
func validSettingKey(key string) bool {
	name := strings.TrimPrefix(key, settingPrefix)
	if name == "" {
		return false
	}
	for _, r := range name {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

// settingValue is a value as written after the =, its quotes removed.
func settingValue(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if q := raw[0]; q == '"' || q == '\'' {
		end := strings.IndexByte(raw[1:], q)
		if end < 0 {
			return "", errors.New("the quote is not closed on its line")
		}
		if rest := strings.TrimSpace(raw[end+2:]); rest != "" && rest[0] != '#' {
			return "", errors.New("text after the closing quote")
		}
		return raw[1 : end+1], nil
	}
	for i := 1; i < len(raw); i++ {
		if raw[i] == '#' && (raw[i-1] == ' ' || raw[i-1] == '\t') {
			return strings.TrimSpace(raw[:i]), nil
		}
	}
	return raw, nil
}
