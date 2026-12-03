// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/agaetis-it/takecare-agents/internal/training"
)

const (
	cmdConfig  = "config"
	cmdView    = "view"
	flagEnv    = "--env-file"
	envXDGConf = "XDG_CONFIG_HOME"
	chmodFix   = "chmod 600 "
	keyA       = "TAKECARE_A"
	keyB       = "TAKECARE_B"
	keyC       = "TAKECARE_C"
	keyE       = "TAKECARE_E"
	srcUser    = "user"
	srcNamed   = "named"
	srcEnv     = "env"
	valOne     = "one"
)

// sampleValue is a value that must never reach the output; built at run
// time so that no secret-shaped literal sits in the repository.
func sampleValue(tag string) string { return "tcsample-" + tag + "-" + strings.Repeat("q", 12) }

// writeSettings writes a settings file with mode and returns its path.
func writeSettings(t *testing.T, dir, name, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil { // the umask may have narrowed it
		t.Fatal(err)
	}
	return p
}

// userFile writes the user's settings file under a new XDG_CONFIG_HOME.
func userFile(t *testing.T, env map[string]string, body string, mode os.FileMode) string {
	t.Helper()
	conf := t.TempDir()
	env[envXDGConf] = conf
	return writeSettings(t, conf, filepath.Join("takecare", "env"), body, mode)
}

// settingsApp is an app whose environment is env.
func settingsApp(env map[string]string) (*app, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return &app{stdout: &out, stderr: &errOut, now: time.Now, cliVersion: trainVersion,
		getenv: func(k string) string { return env[k] }}, &out, &errOut
}

func TestParseSettings(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		want       map[string]string
	}{
		{"plain", "TAKECARE_A=one\n", map[string]string{keyA: valOne}},
		{"export, comments, blank lines and CRLF", "# a comment\n\n  export TAKECARE_A=one\r\nexport\tTAKECARE_B=two # trailing\n",
			map[string]string{keyA: valOne, keyB: "two"}},
		{"double quotes kept as written", `TAKECARE_A="a b # not a comment \n"` + " # c\n",
			map[string]string{keyA: `a b # not a comment \n`}},
		{"single quotes", "TAKECARE_A='it'\n", map[string]string{keyA: "it"}},
		{"a # inside a word stays", "TAKECARE_A=a#b\n", map[string]string{keyA: "a#b"}},
		{"no expansion", "TAKECARE_A=$HOME\nTAKECARE_B=\"${HOME}/x\"\nTAKECARE_C=$(id -u)\nTAKECARE_D=`id`\n",
			map[string]string{keyA: "$HOME", keyB: "${HOME}/x", keyC: "$(id -u)", "TAKECARE_D": "`id`"}},
		{"only TAKECARE_ keys", "OPENAI_API_KEY=x\nexport PATH=/evil\ntakecare_a=low\nTAKECARE_A=one\nno equal sign here\n",
			map[string]string{keyA: valOne}},
		{"the last one wins, an empty value unsets", "TAKECARE_A=one\nTAKECARE_A=two\nTAKECARE_B=x\nTAKECARE_B=\n",
			map[string]string{keyA: "two"}},
		{"spaces around the name and the value", "TAKECARE_A = one \n", map[string]string{keyA: valOne}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseSettings(tc.data)
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("(-want +got):\n%s", d)
			}
		})
	}
}

// A malformed TAKECARE_ line is an error naming its line, never its
// content.
func TestParseSettingsErrors(t *testing.T) {
	v := sampleValue("parse")
	for _, tc := range []struct{ name, data, want string }{
		{"unclosed quote", "TAKECARE_A=x\nTAKECARE_MODEL_API_KEY=\"" + v + "\n", "line 2: TAKECARE_MODEL_API_KEY: the quote is not closed"},
		{"text after the quote", "TAKECARE_MODEL_API_KEY='" + v + "' trailing\n", "line 1: TAKECARE_MODEL_API_KEY: text after the closing quote"},
		{"no equal sign", "TAKECARE_" + v + "\n", "line 1: not a TAKECARE_NAME=value line"},
		{"bad name", "TAKECARE_a-b=" + v + "\n", "line 1: not a TAKECARE_NAME=value line"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseSettings(tc.data)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), v) {
				t.Errorf("the error prints the value: %v", err)
			}
		})
	}
}

// The environment, then --env-file (or TAKECARE_ENV_FILE), then the
// user's file; an empty value counts as unset.
func TestSettingsPrecedence(t *testing.T) {
	dir := t.TempDir()
	named := writeSettings(t, dir, "named.env", "TAKECARE_A=named\nTAKECARE_B=named\nTAKECARE_E=\n", 0o600)
	other := writeSettings(t, dir, "other.env", "TAKECARE_A=other\n", 0o600)
	for _, tc := range []struct {
		name    string
		flag    string
		env     map[string]string
		want    map[string]string
		sources map[string]string
	}{
		{"user file alone", "", map[string]string{},
			map[string]string{keyA: srcUser, keyB: srcUser, keyC: srcUser, keyE: srcUser}, nil},
		{"--env-file beats the user file", named, map[string]string{},
			map[string]string{keyA: srcNamed, keyB: srcNamed, keyC: srcUser, keyE: srcUser}, nil},
		{"TAKECARE_ENV_FILE without the flag", "", map[string]string{envFileEnv: named},
			map[string]string{keyA: srcNamed, keyC: srcUser}, nil},
		{"the flag beats TAKECARE_ENV_FILE", other, map[string]string{envFileEnv: named},
			map[string]string{keyA: "other", keyB: srcUser}, nil},
		{"the environment beats every file", named, map[string]string{keyA: srcEnv, keyC: srcEnv},
			map[string]string{keyA: srcEnv, keyB: srcNamed, keyC: srcEnv}, nil},
		{"an empty environment value counts as unset", named, map[string]string{keyA: ""},
			map[string]string{keyA: srcNamed}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userFile(t, tc.env, "TAKECARE_A=user\nTAKECARE_B=user\nTAKECARE_C=user\nTAKECARE_E=user\n", 0o600)
			a, _, errOut := settingsApp(tc.env)
			if err := a.readSettings(tc.flag); err != nil {
				t.Fatal(err)
			}
			for k, want := range tc.want {
				if got := a.setting(k); got != want {
					t.Errorf("%s = %q, want %q", k, got, want)
				}
			}
			if errOut.Len() > 0 {
				t.Errorf("stderr %q", errOut)
			}
		})
	}
}

// A .env in the current directory is not read: neither its values nor
// its mode matter.
func TestDotEnvInWorkingDirectoryNotRead(t *testing.T) {
	work := t.TempDir()
	v := sampleValue("dotenv")
	writeSettings(t, work, ".env", training.ModelKeyEnv+"="+v+"\nTAKECARE_ACCESSIBLE=1\n", 0o644)
	t.Chdir(work)
	env := map[string]string{}
	a, out, errOut := settingsApp(env)
	if code := a.run(t.Context(), []string{cmdConfig, cmdView, outputFlag, outputJSON}); code != ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	if a.setting(training.ModelKeyEnv) != "" || a.setting(accessibleEnvKey) != "" {
		t.Error("a setting came from ./.env")
	}
	var v1 ConfigView
	if err := json.Unmarshal(out.Bytes(), &v1); err != nil {
		t.Fatal(err)
	}
	if len(v1.Settings) != 0 || strings.Contains(out.String(), ".env") || errOut.Len() > 0 {
		t.Errorf("config view names ./.env: %s, stderr %q", out, errOut)
	}
}

// A file holding the model key and open beyond its owner is refused, exit
// 2, naming the file and the fix, never the value; through every source
// and every command that reads settings.
func TestSettingsFileWithKeyTooOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes on Windows")
	}
	v := sampleValue("open")
	for _, mode := range []os.FileMode{0o644, 0o640, 0o604, 0o700} {
		for _, tc := range []struct {
			name string
			args func(p string) []string
			env  func(env map[string]string, p string)
		}{
			{"config view, user file", func(string) []string { return []string{cmdConfig, cmdView} }, nil},
			{"config view, --env-file", func(p string) []string { return []string{cmdConfig, cmdView, flagEnv, p} }, nil},
			{"training up, TAKECARE_ENV_FILE", func(string) []string { return []string{cmdTraining, trainUp} },
				func(env map[string]string, p string) { env[envFileEnv] = p }},
			{cmdInit, func(p string) []string { return []string{cmdInit, flagEnv, p, "--no-commit"} }, nil},
		} {
			t.Run(tc.name+" "+mode.String(), func(t *testing.T) {
				env := map[string]string{envState: t.TempDir(), envPath: t.TempDir()}
				var p string
				if tc.name == "config view, user file" {
					p = userFile(t, env, "export "+training.ModelKeyEnv+"=\""+v+"\"\n", mode)
				} else {
					p = writeSettings(t, t.TempDir(), "s.env", training.ModelKeyEnv+"="+v+"\n", mode)
				}
				if tc.env != nil {
					tc.env(env, p)
				}
				a, out, errOut := settingsApp(env)
				code := a.run(t.Context(), tc.args(p))
				all := out.String() + errOut.String()
				if code != ExitError || !strings.Contains(errOut.String(), p) || !strings.Contains(errOut.String(), chmodFix+p) {
					t.Errorf("exit %d, stderr %q; want 2 naming %s and the fix", code, errOut, p)
				}
				if strings.Contains(all, v) {
					t.Errorf("the value is printed: %q", all)
				}
			})
		}
	}
}

// Modes 0600 and 0400 hold the key; a file without the key that is too
// open is read with a warning.
func TestSettingsFileModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes on Windows")
	}
	v := sampleValue("modes")
	for _, mode := range []os.FileMode{0o600, 0o400} {
		env := map[string]string{}
		userFile(t, env, training.ModelKeyEnv+"="+v+"\n", mode)
		a, _, errOut := settingsApp(env)
		if err := a.readSettings(""); err != nil || a.setting(training.ModelKeyEnv) != v || errOut.Len() > 0 {
			t.Errorf("mode %v: %v, stderr %q", mode, err, errOut)
		}
	}
	env := map[string]string{}
	p := userFile(t, env, "TAKECARE_ACCESSIBLE=1\n", 0o644)
	a, _, errOut := settingsApp(env)
	if err := a.readSettings(""); err != nil || a.setting(accessibleEnvKey) != "1" {
		t.Fatalf("%v", err)
	}
	if !strings.Contains(errOut.String(), "warning") || !strings.Contains(errOut.String(), chmodFix+p) {
		t.Errorf("no warning: %q", errOut)
	}
	// A too open file with no TAKECARE_ key says nothing.
	env = map[string]string{}
	userFile(t, env, "OTHER=1\n", 0o644)
	a, _, errOut = settingsApp(env)
	if err := a.readSettings(""); err != nil || errOut.Len() > 0 {
		t.Errorf("%v, stderr %q", err, errOut)
	}
}

// A missing user file is fine; a missing file the person names is an
// error, by flag or by variable.
func TestSettingsMissingFiles(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.env")
	for _, tc := range []struct {
		name string
		args []string
		env  map[string]string
		code int
	}{
		{"no user file", []string{cmdConfig, cmdView}, map[string]string{envXDGConf: t.TempDir()}, ExitOK},
		{"no configuration directory known", []string{cmdConfig, cmdView}, map[string]string{}, ExitOK},
		{"--env-file missing", []string{cmdConfig, cmdView, flagEnv, missing}, map[string]string{}, ExitError},
		{"TAKECARE_ENV_FILE missing", []string{cmdConfig, cmdView}, map[string]string{envFileEnv: missing}, ExitError},
		{"--env-file missing on training", []string{cmdTraining, trainReset, flagEnv, missing}, map[string]string{envState: t.TempDir()}, ExitError},
		{"--env-file a directory", []string{cmdConfig, cmdView, flagEnv, t.TempDir()}, map[string]string{}, ExitError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, errOut := settingsApp(tc.env)
			code := a.run(t.Context(), tc.args)
			if code != tc.code {
				t.Errorf("exit %d, want %d, stderr %q", code, tc.code, errOut)
			}
			if tc.code == ExitError && !strings.Contains(errOut.String(), "settings file") {
				t.Errorf("stderr %q does not name the settings file", errOut)
			}
		})
	}
}

// config view names each setting's source and what it overrides, and
// never prints a secret's value, in text or JSON.
func TestConfigView(t *testing.T) {
	vEnv, vNamed, vUser := sampleValue("env"), sampleValue("named"), sampleValue("user")
	named := writeSettings(t, t.TempDir(), "named.env", training.ModelKeyEnv+"="+vNamed+"\nTAKECARE_EXTRA="+vNamed+"\n", 0o600)
	env := map[string]string{training.ModelKeyEnv: vEnv}
	user := userFile(t, env, training.ModelKeyEnv+"="+vUser+"\nTAKECARE_ACCESSIBLE=1\n", 0o600)

	a, out, errOut := settingsApp(env)
	if code := a.run(t.Context(), []string{cmdConfig, cmdView, flagEnv, named, outputFlag, outputJSON}); code != ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	var got ConfigView
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := ConfigView{SchemaVersion: configSchemaVersion,
		Files: []settingsFile{{Kind: kindFlag, Path: named, Found: true}, {Kind: kindUser, Path: user, Found: true}},
		Settings: []SettingView{
			{Key: accessibleEnvKey, Value: "1", Source: user},
			{Key: "TAKECARE_EXTRA", Value: masked, Source: named},
			{Key: training.ModelKeyEnv, Value: masked, Source: fromEnvironment, Overridden: []string{named, user}},
		}}
	if d := cmp.Diff(want, got, cmp.AllowUnexported(settingsFile{}), cmp.FilterPath(func(p cmp.Path) bool {
		return p.Last().String() == ".values"
	}, cmp.Ignore())); d != "" {
		t.Errorf("(-want +got):\n%s", d)
	}

	text, _, errText := settingsApp(env)
	textOut := text.stdout.(*bytes.Buffer)
	if code := text.run(t.Context(), []string{cmdConfig, cmdView, flagEnv, named}); code != ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errText)
	}
	for _, s := range []string{"from environment, overriding " + named + ", " + user, masked, kindFlag, kindUser} {
		if !strings.Contains(textOut.String(), s) {
			t.Errorf("text lacks %q:\n%s", s, textOut)
		}
	}
	for _, s := range []string{vEnv, vNamed, vUser} {
		if strings.Contains(out.String()+errOut.String()+textOut.String()+errText.String(), s) {
			t.Errorf("config view printed a value")
		}
	}
	if code := text.run(t.Context(), []string{cmdConfig}); code != ExitError {
		t.Errorf("config without view: exit %d", code)
	}
}

// config view masks only secrets: the model key, the Slack bot token and
// any secret-named or unknown setting are masked; the known plain settings,
// such as the Slack channels, are shown in clear, the winning one.
func TestConfigViewMasksOnlySecrets(t *testing.T) {
	const onCall, review = "C0ONCALL", "C0REVIEW"
	key, token, other := sampleValue("key"), sampleValue("token"), sampleValue("other")
	secretNamed := []string{"TAKECARE_X_KEY", "TAKECARE_X_TOKEN", "TAKECARE_X_SECRET", "TAKECARE_X_PASSWORD"}
	body := training.ModelKeyEnv + "=" + key + "\nTAKECARE_SLACK_BOT_TOKEN=" + token +
		"\nTAKECARE_SLACK_ONCALL_CHANNEL=C0FILEONCALL\nTAKECARE_SLACK_REVIEW_CHANNEL=" + review + "\nTAKECARE_NOT_KNOWN=" + other + "\n"
	for _, k := range secretNamed {
		body += k + "=" + other + "\n"
	}
	env := map[string]string{slackOnCallChannelEnv: onCall}
	userFile(t, env, body, 0o600)

	a, out, errOut := settingsApp(env)
	if code := a.run(t.Context(), []string{cmdConfig, cmdView, outputFlag, outputJSON}); code != ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	var got ConfigView
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, s := range got.Settings {
		values[s.Key] = s.Value
	}
	want := map[string]string{
		training.ModelKeyEnv: masked, "TAKECARE_SLACK_BOT_TOKEN": masked, "TAKECARE_NOT_KNOWN": masked,
		slackOnCallChannelEnv: onCall, slackReviewChannelEnv: review,
	}
	for _, k := range secretNamed {
		want[k] = masked
	}
	if d := cmp.Diff(want, values); d != "" {
		t.Errorf("values (-want +got):\n%s", d)
	}

	text, _, errText := settingsApp(env)
	textOut := text.stdout.(*bytes.Buffer)
	if code := text.run(t.Context(), []string{cmdConfig, cmdView}); code != ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errText)
	}
	for _, s := range []string{onCall, review} {
		if !strings.Contains(textOut.String(), s) {
			t.Errorf("text lacks %q:\n%s", s, textOut)
		}
	}
	for line := range strings.SplitSeq(textOut.String(), "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "TAKECARE_SLACK_BOT_TOKEN" && f[1] != masked {
			t.Errorf("the bot token is not masked: %s", line)
		}
	}
	all := out.String() + errOut.String() + textOut.String() + errText.String()
	for _, s := range []string{key, token, other, "C0FILEONCALL"} {
		if strings.Contains(all, s) {
			t.Errorf("config view printed %q, a secret or an overridden value:\n%s", s, all)
		}
	}
}

// A setting known to be plain never carries a secret-looking name, and a
// plain value a terminal would not print as written is quoted.
func TestShownValue(t *testing.T) {
	for _, k := range plainSettings {
		if secretSetting(k) {
			t.Errorf("%s is listed plain but masked", k)
		}
	}
	for _, tc := range []struct{ key, value, want string }{
		{accessibleEnvKey, "1", "1"},
		{slackOnCallChannelEnv, "#on-call", "#on-call"},
		{slackOnCallChannelEnv, "a\x1b[2Jb", `"a\x1b[2Jb"`},
		{slackOnCallChannelEnv, "a\tb", `"a\tb"`},
		{training.ModelKeyEnv, "x", masked},
		{"TAKECARE_ACCESSIBLE_TOKEN", "x", masked},
		{"TAKECARE_UNKNOWN", "x", masked},
	} {
		if got := shownValue(tc.key, tc.value); got != tc.want {
			t.Errorf("shownValue(%s, %q) = %q, want %q", tc.key, tc.value, got, tc.want)
		}
	}
}

// Reading the settings exports nothing: a file's values, TAKECARE_ or
// not, never reach the process environment or the environment of the
// binaries training runs; and the files are never written.
func TestSettingsNotExportedNorWritten(t *testing.T) {
	v := sampleValue("export")
	conf := t.TempDir()
	t.Setenv(envXDGConf, conf)
	t.Setenv(training.ModelKeyEnv, "")
	t.Setenv("TAKECARE_ACCESSIBLE", "")
	body := training.ModelKeyEnv + "=" + v + "\nTAKECARE_ACCESSIBLE=1\nTC_SETTINGS_OTHER=" + v + "\n"
	p := writeSettings(t, conf, filepath.Join("takecare", "env"), body, 0o600)
	before, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	a := &app{stdout: &out, stderr: &errOut, now: time.Now}
	if code := a.run(t.Context(), []string{cmdConfig, cmdView}); code != ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errOut.String())
	}
	if a.setting(training.ModelKeyEnv) != v {
		t.Fatal("the user file was not read")
	}
	if os.Getenv(training.ModelKeyEnv) != "" || os.Getenv("TC_SETTINGS_OTHER") != "" || os.Getenv("TAKECARE_ACCESSIBLE") != "" {
		t.Error("a file value was exported to the process environment")
	}
	for _, kv := range a.environ() {
		if strings.Contains(kv, v) {
			t.Errorf("the binaries' environment holds a file value: %s", strings.SplitN(kv, "=", 2)[0])
		}
	}
	after, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p) //nolint:gosec // G304: the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body || !after.ModTime().Equal(before.ModTime()) || after.Mode() != before.Mode() {
		t.Error("the settings file was written")
	}
}
