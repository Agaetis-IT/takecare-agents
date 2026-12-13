// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/agaetis-it/takecare-agents/internal/equipment/listfile"
	"github.com/agaetis-it/takecare-agents/internal/kubeview"
	"github.com/agaetis-it/takecare-agents/internal/mapserver"
	"github.com/agaetis-it/takecare-agents/internal/questionnaire"
	"github.com/agaetis-it/takecare-agents/internal/questionnaire/builtin"
)

// validateSchemaVersion versions the shape of validate --output json.
const validateSchemaVersion = 1

// Validation is what validate prints.
type Validation struct {
	SchemaVersion int    `json:"schemaVersion"`
	MapDir        string `json:"mapDir"`
	Valid         bool   `json:"valid"`
	Entries       int    `json:"entries"`
	// Faults are every fault at once, each naming its file as
	// map/<type>/<name>.yaml.
	Faults []string `json:"faults"`
	// QuestionsDir is the directory of question files --questions gave,
	// and Questions what it holds once loaded with the built-in set.
	QuestionsDir string `json:"questionsDir,omitempty"`
	Questions    int    `json:"questions,omitempty"`
	Outputs      int    `json:"outputs,omitempty"`
	// QuestionFaults are every fault of every question file at once, each
	// naming its file.
	QuestionFaults []string `json:"questionFaults,omitempty"`
	// EquipmentFile is the equipment list's file --equipment gave, and
	// EquipmentFaults every fault of it (spec 18 §6.3).
	EquipmentFile   string   `json:"equipmentFile,omitempty"`
	EquipmentFaults []string `json:"equipmentFaults,omitempty"`
}

func (a *app) validate(ctx context.Context, args []string) int {
	var (
		c             common
		mapDir        string
		questionsDir  string
		equipmentFile string
	)
	flags := a.newFlags("validate")
	c.register(flags)
	flags.StringVar(&mapDir, "map-dir", "map", "the Map directory")
	flags.StringVar(&questionsDir, "questions", "", "also check the question files of this directory, without running them")
	flags.StringVar(&equipmentFile, "equipment", "", "check this equipment list's file instead of the Map; the Map too with --map-dir")
	if code := a.parse(flags, &c, args); code >= 0 {
		return code
	}
	// With --equipment, the Map is checked only when --map-dir is given.
	withMap := equipmentFile == ""
	flags.Visit(func(f *flag.Flag) { withMap = withMap || f.Name == "map-dir" })
	v := Validation{SchemaVersion: validateSchemaVersion, Valid: true}
	if withMap {
		files, err := readMapDir(mapDir)
		if err != nil {
			return a.fail("validate: %v", err)
		}
		v.MapDir, v.Faults = mapDir, faults(files)
		if v.Valid = len(v.Faults) == 0; v.Valid {
			v.Entries = entries(files)
		}
	}
	if equipmentFile != "" {
		raw, err := os.ReadFile(equipmentFile) //nolint:gosec // the file the person names
		if err != nil {
			return a.fail("validate: read the equipment file: %v", err)
		}
		v.EquipmentFile = equipmentFile
		if v.EquipmentFaults, err = listfile.Check(ctx, raw); err != nil {
			return a.fail("validate: %v", err)
		}
		v.Valid = v.Valid && len(v.EquipmentFaults) == 0
	}
	var err error
	if questionsDir != "" {
		if err := checkQuestions(questionsDir, &v); err != nil {
			return a.fail("validate: %v", err)
		}
		v.Valid = v.Valid && len(v.QuestionFaults) == 0
	}
	if c.output == outputJSON {
		err = a.printJSON(v)
	} else {
		err = a.printValidation(v)
	}
	if err != nil {
		return a.fail("validate: %v", err)
	}
	if !v.Valid {
		return ExitFinding
	}
	return ExitOK
}

// checkQuestions loads the question files of dir with the built-in set
// (an id of theirs may not redefine one of it),
// every fault at once. A directory without a question file is a fault: a
// check that read nothing did not pass.
func checkQuestions(dir string, v *Validation) error {
	v.QuestionsDir = dir
	extra, err := questionnaire.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(extra) == 0 {
		v.QuestionFaults = []string{dir + ": no .yaml or .yml question file"}
		return nil
	}
	set, err := questionnaire.Load(builtin.Sources(), extra)
	var faults questionnaire.Faults
	switch {
	case errors.As(err, &faults):
		for _, f := range faults {
			v.QuestionFaults = append(v.QuestionFaults, f.String())
		}
	case err != nil:
		return err
	default:
		v.Questions, v.Outputs = len(set.Questions), len(set.Outputs)
	}
	return nil
}

func (a *app) printValidation(v Validation) error {
	var b strings.Builder
	switch {
	case v.MapDir == "":
	case len(v.Faults) == 0:
		fmt.Fprintf(&b, "%s: valid, %d entries\n", v.MapDir, v.Entries)
	default:
		fmt.Fprintf(&b, "%s: %d faults\n  %s\n", v.MapDir, len(v.Faults), strings.Join(lines(v.Faults), "\n  "))
	}
	switch {
	case v.EquipmentFile == "":
	case len(v.EquipmentFaults) == 0:
		fmt.Fprintf(&b, "%s: valid\n", v.EquipmentFile)
	default:
		fmt.Fprintf(&b, "%s: %d faults\n  %s\n", v.EquipmentFile, len(v.EquipmentFaults), strings.Join(lines(v.EquipmentFaults), "\n  "))
	}
	switch {
	case v.QuestionsDir == "":
	case len(v.QuestionFaults) == 0:
		fmt.Fprintf(&b, "%s: valid, %d questions, %d outputs\n", v.QuestionsDir, v.Questions, v.Outputs)
	default:
		fmt.Fprintf(&b, "%s: %d faults\n  %s\n", v.QuestionsDir, len(v.QuestionFaults), strings.Join(lines(v.QuestionFaults), "\n  "))
	}
	// A fault may quote a value of the files: it reaches the terminal
	// without its control sequences.
	_, err := io.WriteString(a.stdout, kubeview.Printable(b.String()))
	return err
}

// lines is each fault on one line.
func lines(faults []string) []string {
	out := make([]string, len(faults))
	for i, f := range faults {
		out[i] = kubeview.Line(f)
	}
	return out
}

// faults runs the Map server's checks over files, every fault at once.
func faults(files map[string][]byte) []string {
	_, errs := mapserver.Check(files)
	out := make([]string, 0, len(errs))
	for _, err := range errs {
		out = append(out, err.Error())
	}
	return out
}

// entries counts the entry files, the README left out.
func entries(files map[string][]byte) int {
	n := 0
	for p := range files {
		if p != mapReadme {
			n++
		}
	}
	return n
}

const mapReadme = "map/README.md"

// readMapDir reads the files of a Map directory as the Map server does,
// by path under map/, dotfiles left out. It reads through an os.Root, so
// that a symbolic link cannot lead it outside the directory.
func readMapDir(dir string) (map[string][]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open the Map directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	fsys := root.FS()
	files := map[string][]byte{}
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case p != "." && strings.HasPrefix(d.Name(), "."):
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		case d.IsDir():
			return nil
		}
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		files[path.Join("map", p)] = raw
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the Map directory %s: %w", dir, err)
	}
	return files, nil
}
