// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bothDirs runs the given test for a download and an upload of a directory.
func bothDirs(t *testing.T, fun func(t *testing.T, cp func(pc *podCopy, src, dst string) (string, error))) {
	t.Run("download", func(t *testing.T) {
		fun(t, func(pc *podCopy, src, dst string) (string, error) { return pc.downloadDir(t.Context(), src, dst) })
	})
	t.Run("upload", func(t *testing.T) {
		fun(t, func(pc *podCopy, src, dst string) (string, error) { return pc.uploadDir(t.Context(), src, dst) })
	})
}

var longName = strings.Repeat("a long name ", 15) + ".txt"

// makeTestDir makes a directory to copy, returning its path.
func makeTestDir(t *testing.T, dir string) string {
	src := filepath.Join(dir, "it's a dir")
	require.NoError(t, os.MkdirAll(filepath.Join(src, "sub", "empty"), 0755))
	randomFile(t, filepath.Join(src, "x.bin"), 3*copyBlock+123)
	require.NoError(t, os.WriteFile(filepath.Join(src, "sub", "run.sh"), []byte("hi"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(src, "sub", longName), []byte("long"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(src, ".hidden"), nil, 0644))
	require.NoError(t, os.Symlink("sub/run.sh", filepath.Join(src, "link")))
	return src
}

func assertDirCopied(t *testing.T, src, dst string) {
	t.Helper()
	x, err := os.ReadFile(filepath.Join(src, "x.bin"))
	require.NoError(t, err)
	assertCopied(t, x, filepath.Join(dst, "x.bin"))
	assertCopied(t, []byte("long"), filepath.Join(dst, "sub", longName))
	assertCopied(t, []byte{}, filepath.Join(dst, ".hidden"))
	assert.DirExists(t, filepath.Join(dst, "sub", "empty"))
	fi, err := os.Stat(filepath.Join(dst, "sub", "run.sh"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0755), fi.Mode())
	ln, err := os.Readlink(filepath.Join(dst, "link"))
	require.NoError(t, err)
	assert.Equal(t, "sub/run.sh", ln)
	for _, d := range []string{src, dst} { // nothing else is left there
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(d), ".*kubecp*"))
		assert.Empty(t, left)
	}
}

func TestPodCopyDir(t *testing.T) {
	bothDirs(t, func(t *testing.T, cp func(pc *podCopy, src, dst string) (string, error)) {
		dir := t.TempDir()
		src := makeTestDir(t, dir)

		// a new directory, with a connection that drops
		drops := 0
		pc := testPodCopy(t, droppingRunner(3*copyBlock/2, false, &drops))
		d, err := cp(pc, src, filepath.Join(dir, "new"))
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, "new"), d)
		assertDirCopied(t, src, d)
		assert.Greater(t, drops, 2)

		// into a directory that is there
		into := filepath.Join(dir, "into")
		require.NoError(t, os.Mkdir(into, 0755))
		d, err = cp(testPodCopy(t, localRunner), src, into)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(into, "it's a dir"), d)
		assertDirCopied(t, src, d)

		// again: replaces the files, and keeps the others
		other := filepath.Join(d, "sub", "other.txt")
		require.NoError(t, os.WriteFile(other, []byte("other"), 0644))
		randomFile(t, filepath.Join(src, "x.bin"), 100)
		_, err = cp(testPodCopy(t, localRunner), src, into)
		require.NoError(t, err)
		assertDirCopied(t, src, d)
		assertCopied(t, []byte("other"), other)

		// over a file
		_, err = cp(testPodCopy(t, localRunner), src, other)
		assert.ErrorContains(t, err, "is not a directory")
		assertCopied(t, []byte("other"), other)
	})
}

// TestPodCopyDirResume tests that the same copy goes on from one that
// was stopped, with a new destination that is not there until the end.
func TestPodCopyDirResume(t *testing.T) {
	bothDirs(t, func(t *testing.T, cp func(pc *podCopy, src, dst string) (string, error)) {
		dir := t.TempDir()
		src := makeTestDir(t, dir)
		dst := filepath.Join(dir, "new")
		drops := 0
		pc := testPodCopy(t, droppingRunner(3*copyBlock/2, false, &drops))
		pc.maxTries = 1
		run := pc.run
		pc.run = func(ctx context.Context, script string, in io.Reader, out io.Writer) error {
			if drops > 0 && strings.Contains(script, "dd ") {
				return errDropped
			}
			return run(ctx, script, in, out)
		}
		_, err := cp(pc, src, dst)
		assert.ErrorIs(t, err, errDropped)
		assert.NoDirExists(t, dst)

		time.Sleep(10 * time.Millisecond)
		pc = testPodCopy(t, localRunner)
		_, err = cp(pc, src, dst)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, pc.startDone, int64(copyBlock))
		assertDirCopied(t, src, dst)
	})
}

func TestPodCopyIsDir(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "x.bin")
	randomFile(t, file, 1)
	pc := testPodCopy(t, localRunner)
	is, err := pc.isDir(t.Context(), dir)
	assert.True(t, is)
	assert.NoError(t, err)
	is, err = pc.isDir(t.Context(), file)
	assert.False(t, is)
	assert.NoError(t, err)
	_, err = pc.isDir(t.Context(), filepath.Join(dir, "none"))
	assert.ErrorContains(t, err, "is not there")
}

// TestPodCopyDownloadJob tests that the matching files of a job are
// fetched, over a connection that drops, replacing earlier versions.
func TestPodCopyDownloadJob(t *testing.T) {
	root, dir := filepath.Join(t.TempDir(), "it's jobs"), t.TempDir()
	jdir := filepath.Join(root, "ore00001")
	require.NoError(t, os.MkdirAll(jdir, 0755))
	want := randomFile(t, filepath.Join(jdir, "a.tsv"), 3*copyBlock+123)
	require.NoError(t, os.WriteFile(filepath.Join(jdir, "job.0.out"), []byte("out\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(jdir, "x.wts"), []byte("no"), 0644))
	local := filepath.Join(dir, "ore00001")
	require.NoError(t, os.MkdirAll(local, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(local, "a.tsv"), []byte("old"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(local, "job.status"), []byte("Finalized"), 0644))
	globs := []string{"*.tsv", "job.label", "job.*.out"}

	drops := 0
	pc := testPodCopy(t, droppingRunner(3*copyBlock/2, false, &drops))
	require.NoError(t, pc.downloadJob(t.Context(), root, "ore00001", globs, dir))
	assert.Greater(t, drops, 2)
	assertCopied(t, want, filepath.Join(local, "a.tsv"))
	assertCopied(t, []byte("out\n"), filepath.Join(local, "job.0.out"))
	assertCopied(t, []byte("Finalized"), filepath.Join(local, "job.status"))
	assert.NoFileExists(t, filepath.Join(local, "x.wts"))
	left, _ := filepath.Glob(filepath.Join(root, ".*fetch*"))
	assert.Empty(t, left)

	// no matching files
	require.NoError(t, testPodCopy(t, localRunner).downloadJob(t.Context(), root, "ore00001", []string{"*.none"}, dir))

	// no such job, and a connection that never works
	pc = testPodCopy(t, localRunner)
	assert.Error(t, pc.downloadJob(t.Context(), root, "ore00009", globs, dir))
	pc = testPodCopy(t, droppingRunner(0, false, &drops))
	assert.ErrorIs(t, pc.downloadJob(t.Context(), root, "ore00001", globs, dir), errDropped)
	assertCopied(t, want, filepath.Join(local, "a.tsv"))
}
