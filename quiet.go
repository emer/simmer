// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
)

// actlLog is the file in the job directory with the output of actl for
// the submission of the job, which is only shown if there is an error.
const actlLog = "job.actl"

// runQuiet runs the given command in the given directory, with no input,
// showing its output only if there is an error. It returns its stdout,
// and all of its output.
func runQuiet(dir string, show io.Writer, name string, args ...string) (stdout, all string, err error) {
	var ob, ab bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	aw := &lockedWriter{w: &ab}
	cmd.Stdout = io.MultiWriter(&ob, aw)
	cmd.Stderr = aw
	err = cmd.Run()
	stdout, all = ob.String(), ab.String()
	if err != nil {
		fmt.Fprint(show, all)
		return stdout, all, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return stdout, all, nil
}

// lockedWriter is a writer that can be used for both stdout and stderr,
// which are copied at the same time.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (lw *lockedWriter) Write(b []byte) (int, error) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	return lw.w.Write(b)
}
