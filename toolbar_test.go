// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"image"
	"os"
	"path/filepath"
	"testing"

	"cogentcore.org/core/core"
	"cogentcore.org/core/styles"
	"cogentcore.org/lab/goal/interpreter"
	"github.com/mitchellh/go-homedir"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestToolbar tests that the toolbar starts with the name of the project,
// which is only shown when one is open, and the File menu.
func TestToolbar(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	homedir.Reset()
	t.Chdir(t.TempDir())
	b, sr := NewSimmerWindow(interpreter.NewInterpreter(interpreter.Options{}))
	sim := filepath.Join(t.TempDir(), "mysim")
	require.NoError(t, os.Mkdir(sim, 0755))
	core.RenderImage(b, core.Locked(b, func() {
		name := sr.Toolbar.Child(0).(*core.Text)
		assert.Equal(t, styles.DisplayNone, name.Styles.Display, "no project")
		require.NoError(t, sr.newProject(sim))
		assert.Equal(t, "mysim", name.Text)
		assert.Equal(t, styles.Flex, name.Styles.Display)

		file := sr.Toolbar.Child(1).(*core.Button)
		assert.Equal(t, "File", file.Text)
		m := core.NewScene()
		file.Menu(m, image.Point{})
		for _, txt := range []string{"Open recent", "Open", "New project", "Edit project"} {
			assert.NotNil(t, core.ButtonByText(m, txt), txt)
			assert.Nil(t, core.ButtonByText(sr.Scene, txt), "%s is only in the menu", txt)
		}
	}))
}
