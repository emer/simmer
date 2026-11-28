// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"cogentcore.org/core/base/fsx"
	"cogentcore.org/core/mvmcore"
	"cogentcore.org/lab/goal/interpreter"
	"cogentcore.org/lab/mvmlab"
	"cogentcore.org/lab/table"
	"cogentcore.org/lab/tensor"
	"cogentcore.org/lab/tensorfs"
)

// Notebooks (cogentcore.org/lab/notebook), and the goal shell of simmer,
// can use the functions of simmer in the simmer package, without an
// import (see [Simmer.simmerValues]), to analyze the results of the jobs
// of the project, e.g., in a notebook in the results directory of the
// simulation:
//
//	simmer.OpenJob("ore00042", "train_run")
//	# in67 := get("ore00042/train_run/Test_In67")

// simmerValues returns the symbols of the simmer package for the goal
// interpreters of simmer and its notebooks, which are the methods of this
// Simmer (as goalrun is for the goal object), with its project.
func (sr *Simmer) simmerValues() map[string]map[string]reflect.Value {
	return map[string]map[string]reflect.Value{
		"github.com/emer/simmer/simmer": {
			"OpenJob":    reflect.ValueOf(sr.OpenJob),
			"OpenJobDir": reflect.ValueOf(OpenJobDir),
			"JobPath":    reflect.ValueOf(sr.JobPath),
			"ProjectDir": reflect.ValueOf(sr.ProjectDir),
		},
	}
}

// newNotebookInterpreter returns a new Goal interpreter for a notebook,
// writing its output to out, which is that of mvmlab with the simmer
// package (see [Simmer.simmerValues]). It is registered in
// [mvmcore.Interpreters].
func (sr *Simmer) newNotebookInterpreter(out io.Writer) (mvmcore.Interpreter, error) {
	in := &mvmlab.Interpreter{Interpreter: interpreter.NewInterpreter(interpreter.Options{Stdout: out})}
	mvmlab.UseGUI(in.Interpreter, sr.simmerValues(), map[string]map[string]reflect.Value{mvmcore.DotPackage: mvmcore.DotValues()})
	in.Config()
	if _, err := in.Interp.Eval("goal", fmt.Sprintf("import . %q\n", mvmcore.DotPackage)); err != nil {
		return nil, err
	}
	return in, nil
}

// ProjectDir returns the directory of the simulation of the open project,
// e.g., to save the plots of a notebook in its results directory.
func (sr *Simmer) ProjectDir() string {
	return sr.StartDir
}

// OpenJob opens the result files (.tsv) of the job of the project with the
// given id into a directory of tensorfs named by the id, in the current
// directory (tensorfs.CurDir), as [OpenJobDir] does, fetching its results
// from the server first if it has none. For example, in a notebook,
// simmer.OpenJob("ore00042", "train_run") opens the job's *_train_run.tsv
// file into ore00042/train_run, whose columns can then be used in Goal
// math, as in # mean(get("ore00042/train_run/Test_In67")).
func (sr *Simmer) OpenJob(jobID string, files ...string) (*tensorfs.Node, error) {
	if !sr.isOpen() {
		return nil, fmt.Errorf("job %s: no simmer project is open", jobID)
	}
	jpath := sr.JobPath(jobID)
	if !isDir(jpath) {
		return nil, fmt.Errorf("job %s is not in the project %s", jobID, sr.StartDir)
	}
	if len(fsx.Filenames(jpath, ".tsv")) == 0 {
		sr.FetchJob(jobID, false)
	}
	return OpenJobDir(jpath, files...)
}

// OpenJobDir opens the result files (.tsv) of the job in the given
// directory, which can be in any project, into a directory of tensorfs
// named by the last element of its path (the job id), in the current
// directory (tensorfs.CurDir), replacing its contents. The files are those
// whose names contain one of the given strings, each into a subdirectory
// named by that string (e.g., "train_run" for Sim_Base_000_train_run.tsv),
// which must match exactly one file, or all the .tsv files if none are
// given, each named by its file name without the extension. Each file
// directory has the columns of the file as values (see
// [tensorfs.DirFromTable]). The label of the job (its job.label file, if
// any) is the string value JobLabel of the job directory.
func OpenJobDir(path string, files ...string) (*tensorfs.Node, error) {
	tsvs := fsx.Filenames(path, ".tsv")
	if len(tsvs) == 0 {
		return nil, fmt.Errorf("no .tsv result files in %s", path)
	}
	type jobFile struct{ name, file string }
	var jfs []jobFile
	if len(files) == 0 {
		for _, f := range tsvs {
			jfs = append(jfs, jobFile{strings.TrimSuffix(f, ".tsv"), f})
		}
	} else {
		for _, s := range files {
			var match []string
			for _, f := range tsvs {
				if strings.Contains(f, s) {
					match = append(match, f)
				}
			}
			if len(match) != 1 {
				return nil, fmt.Errorf("%d result files in %s contain %q, instead of one: %v", len(match), path, s, match)
			}
			jfs = append(jfs, jobFile{s, match[0]})
		}
	}
	jd := tensorfs.CurDir.Dir(filepath.Base(path))
	if err := jd.DeleteAll(); err != nil {
		return nil, err
	}
	var errs []error
	for _, jf := range jfs {
		dt := table.New()
		if err := dt.OpenCSV(fsx.Filename(filepath.Join(path, jf.file)), tensor.Tab); err != nil {
			errs = append(errs, err)
			continue
		}
		tensorfs.DirFromTable(jd.Dir(jf.name), dt)
	}
	if b, err := os.ReadFile(filepath.Join(path, "job.label")); err == nil {
		jd.StringValue("JobLabel", 1).SetString1D(strings.TrimSpace(string(b)), 0)
	}
	return jd, errors.Join(errs...)
}
