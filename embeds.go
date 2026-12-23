// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"fmt"
	"go/build"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"cogentcore.org/core/base/errors"
)

// embedFiles returns the files that the Go code in the given directory
// embeds with go:embed, including those of its tests, as sorted slash
// paths relative to it. As in go build, the files of an embedded directory
// that start with . or _ are only included for a pattern that starts with all:.
func embedFiles(dir string) []string {
	pkg, err := build.ImportDir(dir, 0)
	if err != nil {
		var ng *build.NoGoError
		if !errors.As(err, &ng) {
			errors.Log(err)
		}
		if pkg == nil {
			return nil
		}
	}
	var fls []string
	for _, pat := range slices.Concat(pkg.EmbedPatterns, pkg.TestEmbedPatterns, pkg.XTestEmbedPatterns) {
		pat, all := strings.CutPrefix(pat, "all:")
		matches, err := filepath.Glob(filepath.Join(dir, filepath.FromSlash(pat)))
		if err != nil || len(matches) == 0 {
			errors.Log(fmt.Errorf("simmer: no files for go:embed %s in %s", pat, dir))
			continue
		}
		for _, m := range matches {
			errors.Log(filepath.WalkDir(m, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if nm := d.Name(); p != m && !all && (nm[0] == '.' || nm[0] == '_') {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if !d.Type().IsRegular() {
					return nil
				}
				rel, err := filepath.Rel(dir, p)
				if err == nil {
					fls = append(fls, filepath.ToSlash(rel))
				}
				return err
			}))
		}
	}
	slices.Sort(fls)
	return slices.Compact(fls)
}
