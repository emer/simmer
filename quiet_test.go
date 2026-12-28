// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunQuiet(t *testing.T) {
	dir := t.TempDir()
	run := func(script string) (stdout, all, shown string, err error) {
		var b bytes.Buffer
		stdout, all, err = runQuiet(dir, &b, "sh", "-c", script)
		return stdout, all, b.String(), err
	}
	out, all, shown, err := run("echo packing >&2; echo Warning: policy >&2; echo entry-1")
	require.NoError(t, err)
	assert.Equal(t, "entry-1\n", out)
	assert.Contains(t, all, "Warning: policy")
	assert.Empty(t, shown)

	// everything is shown for an error
	_, all, shown, err = run("echo packing >&2; echo no quota >&2; exit 3")
	assert.ErrorContains(t, err, "exit status 3")
	assert.Equal(t, "packing\nno quota\n", shown)
	assert.Equal(t, all, shown)
}

func TestLocalGoMod(t *testing.T) {
	dir := t.TempDir()
	mod := filepath.Join(dir, "go.mod")
	require.NoError(t, os.WriteFile(mod, []byte("module old\n\ngo 1.27\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0644))
	sr := &Simmer{}
	var b bytes.Buffer
	require.NoError(t, sr.localGoMod(dir, "emer/sims/new", &b))
	got, _ := os.ReadFile(mod)
	assert.Contains(t, string(got), "module emer/sims/new")
	assert.Empty(t, b.String())

	// a version that cannot be found is an error, which is shown
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOFLAGS", "-mod=mod")
	sr.Project.Package, sr.Project.Version = "example.com/none", "v9.9.9"
	assert.Error(t, sr.localGoMod(dir, "emer/sims/new", &b))
	assert.Contains(t, b.String(), "example.com/none")
}
