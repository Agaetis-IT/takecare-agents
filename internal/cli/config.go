// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/agaetis-it/takecare-agents/internal/training"
)

// configSchemaVersion versions the shape of config view --output json.
const configSchemaVersion = 1

// masked stands for a secret value in config view.
const masked = "****"

// secretSuffixes end the name of a setting whose value is a secret:
// config view masks it, whatever the setting.
var secretSuffixes = []string{"_KEY", "_TOKEN", "_SECRET", "_PASSWORD"}

// plainSettings are the settings known to hold no secret: config view
// shows their value. A setting neither here nor secret-named is masked
// too, since the command cannot tell what it holds.
var plainSettings = []string{accessibleEnvKey, slackOnCallChannelEnv, slackReviewChannelEnv}

// The Slack channels the demo posts to (spec 03), shown in clear.
const (
	slackOnCallChannelEnv = "TAKECARE_SLACK_ONCALL_CHANNEL"
	slackReviewChannelEnv = "TAKECARE_SLACK_REVIEW_CHANNEL"
)

// secretSetting tells whether config view masks a setting's value: a
// secret-named one always, and any one it does not know.
func secretSetting(key string) bool {
	for _, s := range secretSuffixes {
		if strings.HasSuffix(key, s) {
			return true
		}
	}
	return !slices.Contains(plainSettings, key)
}

// shownValue is a setting's value as config view prints it: masked when
// secret, else quoted when it holds a character a terminal would not
// print as written.
func shownValue(key, value string) string {
	if secretSetting(key) {
		return masked
	}
	for _, r := range value {
		if !unicode.IsPrint(r) {
			return strconv.Quote(value)
		}
	}
	return value
}

const configUsage = `takecare config view: show the TAKECARE_ settings, the files they come from
and which one wins; a secret's value is masked (spec 13 §3.7).

Usage:
  takecare config view [--env-file F] [--output text|json]

Sources, highest precedence first: the process environment; the file
--env-file or ` + envFileEnv + ` names; the user's file,
$XDG_CONFIG_HOME/takecare/env (or the user's configuration directory:
~/Library/Application Support on macOS). A .env in the current directory
is not read. A file holding ` + training.ModelKeyEnv + ` must have mode 0600 or
narrower. The command reads these files and never writes them.

A value is shown only for a setting known to hold no secret (` + accessibleEnvKey + `,
the Slack channels); a setting whose name ends in _KEY, _TOKEN, _SECRET or
_PASSWORD, and any setting the command does not know, is masked.

` + guideTokenEnv + ` is read from the environment only: a settings file
line holding it is ignored, with a warning naming the file and the line.
`

// ConfigView is what config view prints: the files looked for and the
// settings set, a secret's value masked.
type ConfigView struct {
	SchemaVersion int            `json:"schemaVersion"`
	Files         []settingsFile `json:"files"`
	Settings      []SettingView  `json:"settings"`
}

// SettingView is one setting: where its value comes from, and the lower
// sources it overrides.
type SettingView struct {
	Key string `json:"key"`
	// Value is the value that wins, or **** for a secret or an unknown
	// setting.
	Value string `json:"value"`
	// Source is "environment" or a file's path.
	Source     string   `json:"source"`
	Overridden []string `json:"overridden,omitempty"`
}

// config runs takecare config view.
func (a *app) config(args []string) int {
	if len(args) == 0 || args[0] != "view" {
		if len(args) > 0 && isHelp(args[0]) {
			_, _ = fmt.Fprint(a.stdout, configUsage)
			return ExitOK
		}
		_, _ = fmt.Fprint(a.stderr, configUsage)
		return ExitError
	}
	var c common
	var envFile string
	fs := a.newFlags("config view")
	c.register(fs)
	registerEnvFile(fs, &envFile)
	if code := a.parse(fs, &c, args[1:]); code >= 0 {
		return code
	}
	if err := a.readSettings(envFile); err != nil {
		return a.fail("config view: %v", err)
	}
	v := a.configView()
	if c.output == outputJSON {
		return a.printed(a.printJSON(v), "config view")
	}
	return a.printed(a.printConfig(v), "config view")
}

// configView lists the settings set in the environment or the files.
func (a *app) configView() ConfigView {
	keys := slices.Clone(knownSettings)
	for _, kv := range a.environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, settingPrefix) {
			keys = append(keys, k)
		}
	}
	for _, f := range a.settings.files {
		for k := range f.values {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	v := ConfigView{SchemaVersion: configSchemaVersion, Files: a.settings.files, Settings: []SettingView{}}
	for _, k := range slices.Compact(keys) {
		if k == envFileEnv {
			continue
		}
		var sources []string
		if a.env(k) != "" {
			sources = append(sources, fromEnvironment)
		}
		for _, f := range a.settings.files {
			if f.values[k] != "" {
				sources = append(sources, f.Path)
			}
		}
		if len(sources) > 0 {
			v.Settings = append(v.Settings, SettingView{Key: k, Value: shownValue(k, a.setting(k)), Source: sources[0], Overridden: sources[1:]})
		}
	}
	return v
}

func (a *app) printConfig(v ConfigView) error {
	w := tabwriter.NewWriter(a.stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "Settings files, highest precedence first (the environment comes before them):")
	for _, f := range v.Files {
		state := "absent"
		if f.Found {
			state = "read"
		}
		if f.Warning != "" {
			state += ", too open: chmod 600"
		}
		_, _ = fmt.Fprintf(w, "  %s\t%s\t%s\n", f.Kind, f.Path, state)
	}
	if len(v.Settings) == 0 {
		_, _ = fmt.Fprintln(w, "\nNo TAKECARE_ setting is set.")
		return w.Flush()
	}
	_, _ = fmt.Fprintln(w, "\nSettings, secret values masked:")
	for _, s := range v.Settings {
		from := "from " + s.Source
		if len(s.Overridden) > 0 {
			from += ", overriding " + strings.Join(s.Overridden, ", ")
		}
		_, _ = fmt.Fprintf(w, "  %s\t%s\t%s\n", s.Key, s.Value, from)
	}
	return w.Flush()
}
