// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCopyJobFiles tests that the files of a job are copied when the
// current directory of the goal commands was deleted, as that of the last
// job is when it is deleted, and that a file that cannot be copied is an
// error, for the job not to be submitted without its files.
func TestCopyJobFiles(t *testing.T) {
	t.Chdir(t.TempDir()) // restores the current one
	sr := kubeTestSimmer()
	goalDir := goalrun.Config.Dir
	defer func() {
		goalrun.Config.Dir = goalDir
		clearErrors()
	}()
	sr.Project.Job.SubCmd = true
	sr.Project.CodeDirs = []string{"env"}
	sr.Project.ExtraFiles = []string{"config_job.toml"}
	sr.StartDir = t.TempDir()
	sr.DataRoot = t.TempDir()
	files := []string{"sim.go", "config_job.toml", "env/env.go", "mysim/main.go"}
	for _, f := range files {
		fn := filepath.Join(sr.StartDir, f)
		require.NoError(t, os.MkdirAll(filepath.Dir(fn), 0755))
		require.NoError(t, os.WriteFile(fn, []byte("package main\n"), 0644))
	}
	old := sr.JobPath("ore00001")
	require.NoError(t, os.MkdirAll(old, 0755))
	goalrun.Run("cd", old)
	require.Empty(t, goalrun.Errors)
	require.NoError(t, os.RemoveAll(old))

	jid := "ore00002"
	require.NoError(t, os.MkdirAll(sr.JobPath(jid), 0755))
	require.NoError(t, sr.copyJobFiles(jid, nil))
	for _, f := range files {
		assert.FileExists(t, filepath.Join(sr.JobPath(jid), f))
	}

	sr.Project.ExtraFiles = []string{"missing.toml", "config_job.toml"}
	assert.Error(t, sr.copyJobFiles(jid, nil))
	assert.Empty(t, goalrun.Errors)
}
