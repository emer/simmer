// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"cogentcore.org/core/mvmcore"
	"cogentcore.org/lab/tensorfs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestOpenJob tests opening the result files of a job of the project into
// tensorfs, in Go and from the Goal code of a notebook.
func TestOpenJob(t *testing.T) {
	sr := newTestSimmer(t)
	sim := filepath.Join(t.TempDir(), "mysim")
	require.NoError(t, os.Mkdir(sim, 0755))
	require.NoError(t, sr.newProject(sim))
	jdir := sr.JobPath("job0001")
	require.NoError(t, os.MkdirAll(jdir, 0750))
	write := func(name, s string) {
		require.NoError(t, os.WriteFile(filepath.Join(jdir, name), []byte(s), 0644))
	}
	write("Sim_Base_000_train_run.tsv", "$Run\t#Test_In67\n0\t0.5\n1\t0.7\n")
	write("Sim_Base_000_test_epoch.tsv", "$Epoch\t#Blend\n0\t0.1\n")
	write("job.label", "pfail .4\n")

	root, _ := tensorfs.NewDir("root")
	tensorfs.CurDir = root
	defer func() { tensorfs.CurDir = tensorfs.CurRoot }()

	jd, err := sr.OpenJob("job0001", "train_run")
	require.NoError(t, err)
	assert.Equal(t, "job0001", jd.Name())
	v := jd.Dir("train_run").Value("Test_In67")
	assert.Equal(t, 2, v.Len())
	assert.Equal(t, 0.7, v.Float1D(1))
	assert.Equal(t, "pfail .4", jd.Value("JobLabel").String1D(0))
	assert.Nil(t, jd.Node("test_epoch"), "only the given files")

	// all the files, named by file name; reopening replaces the contents
	jd, err = sr.OpenJob("job0001")
	require.NoError(t, err)
	assert.Nil(t, jd.Node("train_run"))
	assert.Equal(t, 0.1, jd.Dir("Sim_Base_000_test_epoch").Value("Blend").Float1D(0))

	_, err = sr.OpenJob("job0001", "Sim_Base")
	assert.Error(t, err, "two files match")
	_, err = sr.OpenJob("job0002")
	assert.Error(t, err, "no such job")

	// the notebook interpreter has the simmer package
	var out bytes.Buffer
	in, err := mvmcore.Interpreters["Goal"](&out)
	require.NoError(t, err)
	_, err = in.Eval(`simmer.OpenJob("job0001", "train_run")
##
in67 := mean(get("job0001/train_run/Test_In67"))
##
fmt.Println(in67.Float1D(0), simmer.ProjectDir() == ` + "`" + sim + "`" + `)`)
	require.NoError(t, err)
	assert.Equal(t, "0.6 true\n", out.String())

	// notebooks know that simmer is there, and have the notebook package
	hp, ok := in.(interface{ HasPackage(pkg string) bool })
	require.True(t, ok)
	assert.True(t, hp.HasPackage("simmer"))
	assert.True(t, hp.HasPackage("notebook"))
	assert.False(t, hp.HasPackage("nosuchpkg"))
}

// TestDataFiles tests that the data tree of simmer, below its file tree,
// shows the data in tensorfs, as of notebooks, when the files are updated.
func TestDataFiles(t *testing.T) {
	sr := newTestSimmer(t)
	require.NotNil(t, sr.DataFiles)
	tensorfs.CurRoot.Dir("datafilestest").Float64("x", 3)
	defer tensorfs.CurRoot.Delete("datafilestest")
	sr.UpdateFiles()
	assert.NotNil(t, sr.DataFiles.ChildByName("datafilestest"), "the tensorfs directory is in the data tree")
}
