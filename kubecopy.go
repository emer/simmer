// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The connections of kubectl exec can drop at any time, as when a proxy
// closes them, so a [podCopy] of a large file goes on from where it
// stopped, on a new connection, and compares the checksums at the end.
// The data goes to a file with [partSuffix] next to the destination, which
// is renamed at the end, so the destination is always a complete file, and
// a copy that was stopped can go on when it is run again.

const (
	// partSuffix is added to the name of the destination during a copy.
	partSuffix = ".part"

	// copyBlock is the block size of dd: a copy goes on from a multiple of it.
	copyBlock = 1 << 20

	// missingExit is the exit code of the scripts when the source is not
	// a file, for which it makes no sense to try again.
	missingExit = 3
)

// podRunner runs the given sh script in a pod, with the given input and
// output, which can be nil.
type podRunner func(ctx context.Context, script string, in io.Reader, out io.Writer) error

// kubectlRunner returns a [podRunner] that runs scripts with kubectl exec
// in the given pod. It does not use the goal shell, for which each error
// would stop the commands that follow.
func kubectlRunner(ns, pod string) podRunner {
	return func(ctx context.Context, script string, in io.Reader, out io.Writer) error {
		args := []string{"-n", ns, "exec"}
		if in != nil {
			args = append(args, "-i")
		}
		return runCopyCommand(exec.CommandContext(ctx, "kubectl", append(args, pod, "--", "sh", "-c", script)...), in, out)
	}
}

// runCopyCommand runs the given command, with the last line of its stderr
// in the error.
func runCopyCommand(cmd *exec.Cmd, in io.Reader, out io.Writer) error {
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, &stderr
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return fmt.Errorf("%s: %w", msg[strings.LastIndexByte(msg, '\n')+1:], err)
	}
	return err
}

// permanentError is an error for which a copy does not try again.
type permanentError struct{ error }

func (e permanentError) Unwrap() error { return e.error }

// podCopy copies one file to or from a pod.
type podCopy struct {
	run podRunner

	// name is the name of the file, for the progress.
	name string

	// show is where the progress is shown, if it is non-nil.
	show io.Writer

	// maxTries is the number of successive tries that make no progress
	// after which the copy stops.
	maxTries int

	// wait is the time to wait after the first of the tries that make no
	// progress: it doubles for each of them, up to 16 times.
	wait time.Duration

	// stall is the time without any data after which a connection is
	// taken to be lost.
	stall time.Duration

	// size is the size of the file, and done the bytes copied so far.
	size int64
	done atomic.Int64

	// resumes is the number of times that the copy went on after an error.
	resumes int

	// start and startDone are the time when the copy started, and the
	// bytes that were there from an earlier one.
	start     time.Time
	startDone int64
}

func newPodCopy(run podRunner, name string, show io.Writer) *podCopy {
	return &podCopy{run: run, name: name, show: show, maxTries: 6, wait: time.Second, stall: time.Minute, start: time.Now()}
}

// download copies the file at the path src in the pod to the local path dst.
func (pc *podCopy) download(ctx context.Context, src, dst string) error {
	if p, err := filepath.EvalSymlinks(dst); err == nil {
		dst = p // replace the file, not the link to it
	}
	q := shq(src)
	out, err := pc.output(ctx, fmt.Sprintf("[ -f %s ] || { echo %s is not a file >&2; exit %d; }; wc -c < %s", q, q, missingExit, q))
	if err != nil {
		return err
	}
	if pc.size, err = strconv.ParseInt(out, 10, 64); err != nil {
		return err
	}
	part, err := os.OpenFile(dst+partSuffix, os.O_RDWR|os.O_CREATE, 0666)
	if err != nil {
		return err
	}
	defer part.Close()
	have := func() (int64, error) {
		fi, err := part.Stat()
		if err != nil {
			return 0, permanentError{err}
		}
		return fi.Size(), nil
	}
	send := func(ctx context.Context, off int64) error {
		if err := part.Truncate(off); err != nil {
			return permanentError{err}
		}
		if _, err := part.Seek(off, io.SeekStart); err != nil {
			return permanentError{err}
		}
		w := &countWriter{w: part, n: &pc.done}
		// only up to the size, as the file may be growing
		err := pc.run(ctx, fmt.Sprintf("dd if=%s bs=%d skip=%d 2>/dev/null | head -c %d", q, copyBlock, off/copyBlock, pc.size-off), nil, w)
		if w.err != nil { // such as a full disk
			return permanentError{w.err}
		}
		return err
	}
	same := func() (bool, error) {
		remote, err := pc.output(ctx, fmt.Sprintf("head -c %d %s | sha256sum", pc.size, q))
		if err != nil {
			return false, err
		}
		if _, err := part.Seek(0, io.SeekStart); err != nil {
			return false, err
		}
		return sameSum(remote, part)
	}
	if err := pc.transfer(ctx, have, send, same); err != nil {
		return err
	}
	if err := part.Close(); err != nil {
		return err
	}
	return os.Rename(dst+partSuffix, dst)
}

// upload copies the local file src to the path dst in the pod, which can
// be a directory, returning the path of the file there.
func (pc *podCopy) upload(ctx context.Context, src, dst string) (string, error) {
	f, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	pc.size = fi.Size()
	d, err := pc.output(ctx, fmt.Sprintf(`d=%s; [ -d "$d" ] && d="$d"/%s; mkdir -p "$(dirname "$d")" || exit 1; [ -e "$d" ] && d=$(readlink -f "$d"); echo "$d"`, shq(dst), shq(filepath.Base(src))))
	if err != nil {
		return "", err
	}
	q := shq(d + partSuffix)
	have := func() (int64, error) {
		out, err := pc.output(ctx, fmt.Sprintf("if [ -f %s ]; then wc -c < %s; else echo 0; fi", q, q))
		if err != nil {
			return 0, err
		}
		return strconv.ParseInt(out, 10, 64)
	}
	send := func(ctx context.Context, off int64) error {
		r := io.NewSectionReader(f, off, pc.size-off)
		// dd writes at the offset, instead of appending, because the one of
		// a lost connection may still write its last data. Without the echo,
		// kubectl exec ends early, with none of the data written.
		script := fmt.Sprintf("dd of=%s bs=%d seek=%d conv=notrunc 2>/dev/null && echo ok", q, copyBlock, off/copyBlock)
		if off == 0 {
			script = "rm -f " + q + "; " + script
		}
		return pc.run(ctx, script, &countReader{r: r, n: &pc.done}, io.Discard)
	}
	same := func() (bool, error) {
		remote, err := pc.output(ctx, "sha256sum < "+q)
		if err != nil {
			return false, err
		}
		return sameSum(remote, io.NewSectionReader(f, 0, pc.size))
	}
	if err := pc.transfer(ctx, have, send, same); err != nil {
		return d, err
	}
	_, err = pc.output(ctx, fmt.Sprintf("if [ -f %s ]; then mv -f %s %s; fi", q, q, shq(d)))
	return d, err
}

// transfer copies the data of the file, until all of it is there and its
// checksum is right: have returns the size of the data that is there, send
// sends the data from the given offset, which is a multiple of
// [copyBlock], and same returns whether the checksums are the same.
func (pc *podCopy) transfer(ctx context.Context, have func() (int64, error), send func(ctx context.Context, off int64) error, same func() (bool, error)) error {
	defer pc.clearLine()
	n, err := have()
	if err != nil {
		return err
	}
	if n > pc.size {
		n = 0 // from another version of the file
	}
	pc.start, pc.startDone = time.Now(), n
	for restarted := false; ; restarted = true {
		if err := pc.sendAll(ctx, n, have, send); err != nil {
			return err
		}
		pc.showLine("checking")
		ok, err := same()
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		// what was there may be from another version of the file
		if restarted {
			return errors.New("the checksum of the copy is wrong: is the file changing?")
		}
		n = 0
		pc.start, pc.startDone = time.Now(), 0
	}
}

// sendAll sends the data from the given offset to the end of the file, on
// as many connections as it takes.
func (pc *podCopy) sendAll(ctx context.Context, n int64, have func() (int64, error), send func(ctx context.Context, off int64) error) error {
	tries := 0
	// an empty file must still be made
	for first := true; n < pc.size || (first && n == 0); first = false {
		off := n - n%copyBlock
		pc.done.Store(off)
		serr := pc.watch(ctx, func(ctx context.Context) error { return send(ctx, off) })
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var perm permanentError
		if errors.As(serr, &perm) {
			return serr
		}
		got, err := have()
		if err != nil {
			return err
		}
		if got > pc.size {
			return errors.New("the copy is larger than the file: is another copy of it running?")
		}
		if got == pc.size {
			return nil
		}
		// less than a block does not count, as it is sent again
		if got-got%copyBlock > off {
			tries = 0
		} else {
			tries++
			if tries >= pc.maxTries {
				if serr == nil {
					serr = errors.New("the connection closed early")
				}
				return serr
			}
			if err := pc.pause(ctx, tries); err != nil {
				return err
			}
		}
		pc.resumes++
		n = got
	}
	return nil
}

// watch runs the given function, showing the progress while it runs, and
// stopping it when no data is copied for the stall time.
func (pc *podCopy) watch(ctx context.Context, fun func(ctx context.Context) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	res := make(chan error, 1)
	go func() { res <- fun(ctx) }()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	last, at := pc.done.Load(), time.Now()
	pc.showLine("")
	for {
		select {
		case err := <-res:
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			return err
		case <-tick.C:
			if n := pc.done.Load(); n != last {
				last, at = n, time.Now()
			} else if time.Since(at) > pc.stall {
				cancel(fmt.Errorf("no data for %v", pc.stall))
			}
			pc.showLine("")
		}
	}
}

// output runs the given script, returning its output, trying again if
// there is an error, unless it is that the source is not a file.
func (pc *podCopy) output(ctx context.Context, script string) (string, error) {
	for tries := 1; ; tries++ {
		var out bytes.Buffer
		// the marker shows that the output is complete
		err := pc.run(ctx, "set -e; "+script+"; echo ok", nil, &out)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		s, complete := strings.CutSuffix(strings.TrimSpace(out.String()), "ok")
		if err == nil && complete {
			return strings.TrimSpace(s), nil
		}
		if err == nil {
			err = errors.New("the connection closed early")
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == missingExit {
			return "", permanentError{err}
		}
		if tries >= pc.maxTries {
			return "", err
		}
		if err := pc.pause(ctx, tries); err != nil {
			return "", err
		}
	}
}

// pause waits after the given number of tries that made no progress.
func (pc *podCopy) pause(ctx context.Context, tries int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(pc.wait << min(tries-1, 4)):
		return nil
	}
}

// showLine shows the progress, if there is a place to show it, drawing
// its line again, with the given state at the end if it is not empty.
func (pc *podCopy) showLine(state string) {
	if pc.show == nil {
		return
	}
	width := 80
	if w, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && w > 20 {
		width = w
	}
	fmt.Fprint(pc.show, "\r"+pc.line(state, time.Since(pc.start), width)+"\033[K")
}

func (pc *podCopy) clearLine() {
	if pc.show != nil {
		fmt.Fprint(pc.show, "\r\033[K")
	}
}

// line returns the line that shows the progress after the given time, cut
// to the given width, as:
//
//	45% [=========>          ] 162.0/360.0 MB  2.1 MB/s  1:34  x.wts.gz (2 resumes)
func (pc *podCopy) line(state string, elapsed time.Duration, width int) string {
	done := pc.done.Load()
	frac := 1.0
	if pc.size > 0 {
		frac = min(float64(done)/float64(pc.size), 1)
	}
	const barWidth = 20
	bar := strings.Repeat("=", int(frac*barWidth))
	if len(bar) < barWidth {
		bar += ">" + strings.Repeat(" ", barWidth-len(bar)-1)
	}
	const mb = 1 << 20
	s := fmt.Sprintf("%3d%% [%s] %.1f/%.1f MB", int(frac*100), bar, float64(done)/mb, float64(pc.size)/mb)
	if state != "" {
		s += "  " + state
	} else {
		rate := pc.rate(elapsed)
		left := "-:--"
		if rate > 0 {
			left = minSec(time.Duration(float64(pc.size-done) / rate * float64(time.Second)))
		}
		s += fmt.Sprintf("  %.1f MB/s  %s", rate/mb, left)
	}
	s += "  " + pc.name + pc.resumed()
	if r := []rune(s); len(r) > width-1 {
		s = string(r[:width-1])
	}
	return s
}

// rate returns the bytes per second of this copy, without those that were
// there from an earlier one.
func (pc *podCopy) rate(elapsed time.Duration) float64 {
	if elapsed <= 0 {
		return 0
	}
	return max(float64(pc.done.Load()-pc.startDone)/elapsed.Seconds(), 0)
}

func (pc *podCopy) resumed() string {
	switch pc.resumes {
	case 0:
		return ""
	case 1:
		return " (1 resume)"
	}
	return fmt.Sprintf(" (%d resumes)", pc.resumes)
}

// summary returns a description of the finished copy.
func (pc *podCopy) summary() string {
	el := time.Since(pc.start)
	return fmt.Sprintf("%.1f MB in %s%s, checksum ok", float64(pc.size)/(1<<20), minSec(el), pc.resumed())
}

func minSec(d time.Duration) string {
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

// sameSum returns whether the given output of sha256sum is that of r.
func sameSum(sum string, r io.Reader) (bool, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return false, err
	}
	want, _, _ := strings.Cut(sum, " ")
	return want == hex.EncodeToString(h.Sum(nil)), nil
}

// countWriter adds the bytes written to n, and keeps the error of w.
type countWriter struct {
	w   io.Writer
	n   *atomic.Int64
	err error
}

func (cw *countWriter) Write(b []byte) (int, error) {
	n, err := cw.w.Write(b)
	cw.n.Add(int64(n))
	if err != nil {
		cw.err = err
	}
	return n, err
}

// countReader adds the bytes read to n.
type countReader struct {
	r io.Reader
	n *atomic.Int64
}

func (cr *countReader) Read(b []byte) (int, error) {
	n, err := cr.r.Read(b)
	cr.n.Add(int64(n))
	return n, err
}

// copyTerminal returns stdout if it is a terminal, to show the progress
// of a copy there, and otherwise nil.
func copyTerminal() io.Writer {
	if fi, err := os.Stdout.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		return os.Stdout
	}
	return nil
}
