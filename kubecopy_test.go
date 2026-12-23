// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errDropped = errors.New("websocket: close 1006 (abnormal closure)")

// localRunner runs the scripts on this computer, instead of in a pod.
func localRunner(ctx context.Context, script string, in io.Reader, out io.Writer) error {
	return runCopyCommand(exec.CommandContext(ctx, "sh", "-c", script), in, out)
}

// limitWriter returns an error after n bytes.
type limitWriter struct {
	w io.Writer
	n int
}

func (lw *limitWriter) Write(b []byte) (int, error) {
	if len(b) > lw.n {
		n, _ := lw.w.Write(b[:lw.n])
		lw.n = 0
		return n, errDropped
	}
	lw.n -= len(b)
	return lw.w.Write(b)
}

// droppingRunner loses the connections that carry data after limit bytes:
// quietly, without an error, if quiet.
func droppingRunner(limit int, quiet bool, drops *int) podRunner {
	return func(ctx context.Context, script string, in io.Reader, out io.Writer) error {
		data := strings.Contains(script, "dd ")
		if !data {
			return localRunner(ctx, script, in, out)
		}
		*drops++
		if in != nil {
			in = io.LimitReader(in, int64(limit))
		} else {
			out = &limitWriter{out, limit}
		}
		err := localRunner(ctx, script, in, out)
		if quiet {
			return nil
		}
		return errors.Join(err, errDropped)
	}
}

func testPodCopy(t *testing.T, run podRunner) *podCopy {
	if runtime.GOOS == "windows" {
		t.Skip("not supported")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("no sha256sum")
	}
	pc := newPodCopy(run, "x.bin", nil)
	pc.wait = time.Millisecond
	return pc
}

func randomFile(t *testing.T, file string, n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	require.NoError(t, os.WriteFile(file, b, 0644))
	return b
}

func assertCopied(t *testing.T, want []byte, file string) {
	t.Helper()
	got, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(want, got), "%s is not the same", file)
	assert.NoFileExists(t, file+partSuffix)
}

// both runs the given test for a download and an upload.
func both(t *testing.T, fun func(t *testing.T, cp func(pc *podCopy, src, dst string) error)) {
	t.Run("download", func(t *testing.T) {
		fun(t, func(pc *podCopy, src, dst string) error { return pc.download(t.Context(), src, dst) })
	})
	t.Run("upload", func(t *testing.T) {
		fun(t, func(pc *podCopy, src, dst string) error { _, err := pc.upload(t.Context(), src, dst); return err })
	})
}

func TestPodCopyDrops(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		both(t, func(t *testing.T, cp func(pc *podCopy, src, dst string) error) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "it's x.bin"), filepath.Join(dir, "y.bin")
			want := randomFile(t, src, 10*copyBlock+123)
			drops := 0
			pc := testPodCopy(t, droppingRunner(5*copyBlock/2, quiet, &drops))
			require.NoError(t, cp(pc, src, dst))
			assertCopied(t, want, dst)
			assert.Greater(t, drops, 3)
			assert.Equal(t, drops-1, pc.resumes)
		})
	}
}

// TestPodCopySizes tests the sizes around those of the blocks, over a file
// that is already there.
func TestPodCopySizes(t *testing.T) {
	both(t, func(t *testing.T, cp func(pc *podCopy, src, dst string) error) {
		for _, n := range []int{0, 1, copyBlock - 1, copyBlock, copyBlock + 1} {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "x.bin"), filepath.Join(dir, "y.bin")
			want := randomFile(t, src, n)
			require.NoError(t, os.WriteFile(dst, []byte("old"), 0644))
			require.NoError(t, cp(testPodCopy(t, localRunner), src, dst))
			assertCopied(t, want, dst)
		}
	})
}

// TestPodCopyPart tests that a copy goes on from that of an earlier one
// that was stopped, unless that is from another version of the file.
func TestPodCopyPart(t *testing.T) {
	both(t, func(t *testing.T, cp func(pc *podCopy, src, dst string) error) {
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "x.bin"), filepath.Join(dir, "y.bin")
		want := randomFile(t, src, 4*copyBlock)

		require.NoError(t, os.WriteFile(dst+partSuffix, want[:3*copyBlock+5], 0644))
		pc := testPodCopy(t, localRunner)
		require.NoError(t, cp(pc, src, dst))
		assertCopied(t, want, dst)
		assert.Equal(t, int64(3*copyBlock+5), pc.startDone)

		for _, n := range []int{2 * copyBlock, 4 * copyBlock, 5 * copyBlock} {
			require.NoError(t, os.WriteFile(dst+partSuffix, make([]byte, n), 0644))
			require.NoError(t, cp(testPodCopy(t, localRunner), src, dst))
			assertCopied(t, want, dst)
		}
	})
}

// TestPodCopyFail tests that a copy that can't go on stops, keeping the
// file that was there, and what it copied.
func TestPodCopyFail(t *testing.T) {
	both(t, func(t *testing.T, cp func(pc *podCopy, src, dst string) error) {
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "x.bin"), filepath.Join(dir, "y.bin")
		randomFile(t, src, 3*copyBlock)
		require.NoError(t, os.WriteFile(dst, []byte("old"), 0644))
		drops := 0
		pc := testPodCopy(t, droppingRunner(100, false, &drops))
		assert.ErrorIs(t, cp(pc, src, dst), errDropped)
		assert.Equal(t, pc.maxTries, drops)
		b, _ := os.ReadFile(dst)
		assert.Equal(t, "old", string(b))
		assert.FileExists(t, dst+partSuffix)
	})
}

func TestPodCopyMissing(t *testing.T) {
	dir := t.TempDir()
	n := 0
	pc := testPodCopy(t, func(ctx context.Context, script string, in io.Reader, out io.Writer) error {
		n++
		return localRunner(ctx, script, in, out)
	})
	dst := filepath.Join(dir, "y.bin")
	assert.ErrorContains(t, pc.download(t.Context(), filepath.Join(dir, "none"), dst), "is not a file")
	assert.Equal(t, 1, n)
	assert.NoFileExists(t, dst+partSuffix)
}

// TestPodCopyStall tests that a connection without any data is dropped,
// and that a copy stops when its context is done.
func TestPodCopyStall(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "x.bin"), filepath.Join(dir, "y.bin")
	want := randomFile(t, src, copyBlock)
	stalled := false
	pc := testPodCopy(t, func(ctx context.Context, script string, in io.Reader, out io.Writer) error {
		if strings.Contains(script, "dd ") && !stalled {
			stalled = true
			<-ctx.Done()
			return ctx.Err()
		}
		return localRunner(ctx, script, in, out)
	})
	pc.stall = 100 * time.Millisecond
	require.NoError(t, pc.download(t.Context(), src, dst))
	assertCopied(t, want, dst)

	stalled = false
	pc.stall = time.Minute
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	assert.ErrorIs(t, pc.download(ctx, src, dst), context.DeadlineExceeded)
}

func TestPodCopyLine(t *testing.T) {
	pc := newPodCopy(nil, "x.wts.gz", nil)
	pc.size = 360 * copyBlock
	pc.done.Store(180 * copyBlock)
	pc.startDone = 80 * copyBlock
	pc.resumes = 2
	assert.Equal(t, " 50% [==========>         ] 180.0/360.0 MB  2.0 MB/s  1:30  x.wts.gz (2 resumes)", pc.line("", 50*time.Second, 100))
	assert.Len(t, pc.line("", 50*time.Second, 60), 59)
}
