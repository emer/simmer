// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// A directory is copied as one .tar.gz archive of its contents, so that
// a [podCopy] of it can go on from where it stopped, as for any file, and
// many small files are as fast as a large one. The archive is unpacked at
// the destination, and deleted. A new destination directory is there only
// when all of its files are, and otherwise the files are added to it,
// replacing those with the same names, without deleting any others.
//
// The archives have the same bytes each time if the files are the same,
// so that the same command goes on from a copy that was stopped.

// archiveName returns the name of the archive of the directory with the
// given base name, during a copy, next to the source or destination.
func archiveName(base string) string {
	return "." + base + ".kubecp.tar.gz"
}

// unpackName returns the name of the directory in which the archive of a
// new directory with the given base name is unpacked, before it is renamed.
func unpackName(base string) string {
	return "." + base + ".kubecp"
}

// isDir returns whether the given path in the pod is a directory,
// and an error if it is not there.
func (pc *podCopy) isDir(ctx context.Context, src string) (bool, error) {
	q := shq(src)
	out, err := pc.output(ctx, fmt.Sprintf("if [ -d %s ]; then echo dir; elif [ -e %s ]; then echo file; else echo %s is not there >&2; exit %d; fi", q, q, q, missingExit))
	return out == "dir", err
}

// uploadDir copies the local directory src to the path dst in the pod. If
// dst is a directory, it is copied into it, as with cp -r. It returns the
// path of the directory there.
func (pc *podCopy) uploadDir(ctx context.Context, src, dst string) (string, error) {
	src, err := filepath.Abs(src)
	if err != nil {
		return "", err
	}
	// first, for any error, as packing can take a while
	d, err := pc.output(ctx, fmt.Sprintf(`d=%s; [ -d "$d" ] && d="$d"/%s; if [ -e "$d" ] && [ ! -d "$d" ]; then echo "$d is not a directory" >&2; exit %d; fi; mkdir -p "$(dirname "$d")" || exit 1; echo "$d"`, shq(dst), shq(filepath.Base(src)), missingExit))
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "kubecp")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	arc := filepath.Join(tmp, "dir.tar.gz")
	pc.showState("packing")
	if err := packDir(ctx, src, arc); err != nil {
		pc.clearLine()
		return "", err
	}
	parent, base := path.Split(d)
	rarc := parent + archiveName(base)
	if _, err := pc.upload(ctx, arc, rarc); err != nil {
		return d, err
	}
	pc.showState("unpacking")
	defer pc.clearLine()
	// -v so that there is output while it runs, to keep the connection, and
	// -o to not set the owner. The archive is deleted last, so that this
	// can be run again.
	_, err = pc.output(ctx, fmt.Sprintf(`d=%s; a=%s; t=%s
if [ ! -f "$a" ]; then [ -d "$d" ]
elif [ -d "$d" ]; then tar -xzvof "$a" -C "$d" && rm -f "$a"
else mkdir -p "$t" && tar -xzvof "$a" -C "$t" && mv "$t" "$d" && rm -f "$a"; fi`, shq(d), shq(rarc), shq(parent+unpackName(base))))
	return d, err
}

// downloadDir copies the directory src in the pod to the local path dst.
// If dst is a directory, it is copied into it, as with cp -r. It returns
// the path of the local directory.
func (pc *podCopy) downloadDir(ctx context.Context, src, dst string) (string, error) {
	src = path.Clean(src)
	if st, err := os.Stat(dst); err == nil {
		if !st.IsDir() {
			return "", fmt.Errorf("%s is not a directory", dst)
		}
		dst = filepath.Join(dst, path.Base(src))
	}
	dst, err := filepath.Abs(dst)
	if err != nil {
		return "", err
	}
	parent, base := filepath.Split(dst)
	rarc := path.Join(path.Dir(src), archiveName(path.Base(src)))
	pc.showState("packing")
	// The archive of a copy that was stopped is used if nothing is newer.
	// Each try has its own file, as that of a lost connection may still run.
	_, err = pc.output(ctx, fmt.Sprintf(`s=%s; a=%s
if [ ! -f "$a" ] || [ -n "$(find "$s" -newer "$a" | head -n 1)" ]; then tar -czvf "$a.$$" -C "$s" . && mv -f "$a.$$" "$a"; fi`, shq(src), shq(rarc)))
	pc.clearLine()
	if err != nil {
		return "", err
	}
	arc := filepath.Join(parent, archiveName(base))
	if err := pc.download(ctx, rarc, arc); err != nil {
		return dst, err
	}
	pc.showState("unpacking")
	defer pc.clearLine()
	if _, err := os.Stat(dst); err == nil {
		err = unpackDir(ctx, arc, dst)
		if err != nil {
			return dst, err
		}
	} else {
		t := filepath.Join(parent, unpackName(base))
		if err := unpackDir(ctx, arc, t); err != nil {
			return dst, err
		}
		if err := os.Rename(t, dst); err != nil {
			return dst, err
		}
	}
	err = os.Remove(arc)
	_, rerr := pc.output(ctx, "rm -f "+shq(rarc)+" "+shq(rarc)+".*")
	return dst, errors.Join(err, rerr)
}

// downloadJob copies the files of the job jid that match the given globs,
// in its directory in root in the pod, to dir/jid, as one archive. The
// globs are not quoted. It is not an error if there are no such files.
func (pc *podCopy) downloadJob(ctx context.Context, root, jid string, globs []string, dir string) error {
	rarc := path.Join(root, "."+jid+".fetch.tar.gz")
	// a snapshot of the files, as those of a running job are growing
	out, err := pc.output(ctx, fmt.Sprintf(`cd %s; a=%s; set --
for f in %s; do if [ -f "$f" ]; then set -- "$@" "$f"; fi; done
if [ $# -gt 0 ]; then tar -czvf "$a.$$" "$@"; mv -f "$a.$$" "$a"; else echo nofiles; fi`, shq(path.Join(root, jid)), shq(rarc), strings.Join(globs, " ")))
	if err != nil {
		return err
	}
	if out == "nofiles" {
		return nil
	}
	tmp, err := os.MkdirTemp("", "simmer-fetch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	arc := filepath.Join(tmp, "files.tar.gz")
	if err := pc.download(ctx, rarc, arc); err != nil {
		return err
	}
	if err := unpackDir(ctx, arc, filepath.Join(dir, jid)); err != nil {
		return err
	}
	_, err = pc.output(ctx, "rm -f "+shq(rarc)+" "+shq(rarc)+".*")
	return err
}

// showState shows the given state of the copy of a directory.
func (pc *podCopy) showState(state string) {
	if pc.show != nil {
		fmt.Fprintf(pc.show, "\r%s %s\033[K", state, pc.name)
	}
}

// packDir writes the contents of the directory dir to the .tar.gz file
// arc, with the same bytes each time. Symbolic links are kept as links,
// other than dir itself.
func packDir(ctx context.Context, dir, arc string) error {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	f, err := os.Create(arc)
	if err != nil {
		return err
	}
	defer f.Close()
	gw, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	tw := tar.NewWriter(gw)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		// The tar of alpine (busybox) supports the GNU format, and not PAX.
		// There are no users or access times, which can change.
		hd := &tar.Header{Format: tar.FormatGNU, Name: "./" + filepath.ToSlash(rel), Mode: int64(fi.Mode().Perm()), ModTime: fi.ModTime().Truncate(time.Second)}
		switch {
		case fi.IsDir():
			hd.Typeflag, hd.Name = tar.TypeDir, hd.Name+"/"
			return tw.WriteHeader(hd)
		case fi.Mode()&fs.ModeSymlink != 0:
			hd.Typeflag = tar.TypeSymlink
			if hd.Linkname, err = os.Readlink(p); err != nil {
				return err
			}
			return tw.WriteHeader(hd)
		case !fi.Mode().IsRegular():
			return nil // a socket etc
		}
		hd.Typeflag, hd.Size = tar.TypeReg, fi.Size()
		if err := tw.WriteHeader(hd); err != nil {
			return err
		}
		r, err := os.Open(p)
		if err != nil {
			return err
		}
		defer r.Close()
		if _, err := io.Copy(tw, r); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		return nil
	})
	return errors.Join(err, tw.Close(), gw.Close(), f.Close())
}

// unpackDir unpacks the .tar.gz file arc into the directory dir, making it
// if it is not there. It does not write anything outside of dir.
func unpackDir(ctx context.Context, arc, dir string) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := os.Open(arc)
	if err != nil {
		return err
	}
	defer f.Close()
	gr, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		return err
	}
	tr := tar.NewReader(gr)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		hd, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := unpackFile(root, hd, tr); err != nil {
			return err
		}
	}
}

// unpackFile makes the file with the given header, with the data from r.
func unpackFile(root *os.Root, hd *tar.Header, r io.Reader) error {
	name := path.Clean(hd.Name)
	if name == "." {
		return nil
	}
	if hd.Typeflag == tar.TypeDir {
		return root.MkdirAll(name, 0755)
	}
	if err := root.MkdirAll(path.Dir(name), 0755); err != nil {
		return err
	}
	// a new file, and not the target of a link
	if fi, err := root.Lstat(name); err == nil && !fi.IsDir() {
		if err := root.Remove(name); err != nil {
			return err
		}
	}
	switch hd.Typeflag {
	case tar.TypeSymlink:
		return root.Symlink(hd.Linkname, name)
	case tar.TypeLink:
		return root.Link(path.Clean(hd.Linkname), name)
	case tar.TypeReg:
		w, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fs.FileMode(hd.Mode).Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(w, r)
		return errors.Join(err, w.Close(), root.Chtimes(name, hd.ModTime, hd.ModTime))
	}
	return nil
}
