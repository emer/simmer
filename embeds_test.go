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

func TestCopyEmbeds(t *testing.T) {
	dir := t.TempDir()
	write := func(f, s string) {
		fn := filepath.Join(dir, f)
		require.NoError(t, os.MkdirAll(filepath.Dir(fn), 0755))
		require.NoError(t, os.WriteFile(fn, []byte(s), 0644))
	}
	assert.Empty(t, embedFiles(dir)) // no Go code
	write("a.go", "package a\n\nimport \"embed\"\n\n//go:embed props.csv *.txt\nvar f embed.FS\n\n//go:embed data\nvar d embed.FS\n")
	write("a_test.go", "package a\n\nimport _ \"embed\"\n\n//go:embed test.csv\nvar s string\n")
	for _, f := range []string{"props.csv", "x.txt", "it's y.txt", "data/sub/z.png", "data/.hidden", "test.csv", "other.csv"} {
		write(f, f)
	}
	want := []string{"data/sub/z.png", "it's y.txt", "props.csv", "test.csv", "x.txt"}
	assert.Equal(t, want, embedFiles(dir))

	sr := kubeTestSimmer()
	job := filepath.Join(t.TempDir(), "job", "obj")
	sr.copyEmbedsToJob(dir, job, "job/obj")
	for _, f := range want {
		b, err := os.ReadFile(filepath.Join(job, f))
		require.NoError(t, err)
		assert.Equal(t, f, string(b))
	}
	assert.NoFileExists(t, filepath.Join(job, "other.csv"))
}
