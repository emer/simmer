// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKubeQuantity(t *testing.T) {
	assert.Equal(t, 0.5, kubeQuantity("500m"))
	assert.Equal(t, 104.0, kubeQuantity("104"))
	assert.Equal(t, 2.0*(1<<30), kubeQuantity("2Gi"))
	assert.Equal(t, 1024.0*1024, kubeQuantity("1024Ki"))
	assert.Equal(t, 3e9, kubeQuantity("3G"))
	assert.Equal(t, 0.0, kubeQuantity(""))
}

const testQueueNodes = `{"items": [
{"metadata": {"name": "g257"}, "status": {"allocatable": {"cpu": "104", "memory": "512Gi", "nvidia.com/gpu": "8"}}},
{"metadata": {"name": "g256"}, "status": {"allocatable": {"cpu": "104", "memory": "512Gi", "nvidia.com/gpu": "8"}}},
{"metadata": {"name": "g264"}, "spec": {"unschedulable": true}, "status": {"allocatable": {"cpu": "104", "memory": "512Gi", "nvidia.com/gpu": "8"}}}
]}`

const testQueuePods = `{"items": [
{"metadata": {"name": "a-0", "namespace": "obelisk", "labels": {"astera.org/queue-entry": "a"}},
 "spec": {"nodeName": "g256", "containers": [{"resources": {"requests": {"cpu": "16", "memory": "64Gi", "nvidia.com/gpu": "2"}}}]},
 "status": {"phase": "Running"}},
{"metadata": {"name": "deepvision-ore00504-x-0-abc", "namespace": "randy", "labels": {"astera.org/queue-entry": "deepvision-ore00504-x", "batch.kubernetes.io/job-completion-index": "0"}},
 "spec": {"nodeName": "g257", "containers": [{"resources": {"requests": {"cpu": "8", "memory": "1Gi", "nvidia.com/gpu": "1"}}}, {"resources": {"requests": {"cpu": "500m"}}}]},
 "status": {"phase": "Running", "startTime": "2026-12-18T11:00:00Z"}},
{"metadata": {"name": "deepvision-ore00506-y-0-def", "namespace": "randy", "labels": {"astera.org/queue-entry": "deepvision-ore00506-y", "batch.kubernetes.io/job-completion-index": "0"}},
 "spec": {"containers": [{"resources": {"requests": {"nvidia.com/gpu": "1"}}}]},
 "status": {"phase": "Pending"}},
{"metadata": {"name": "done-0", "namespace": "randy", "labels": {"astera.org/queue-entry": "done"}},
 "spec": {"nodeName": "g257", "containers": [{"resources": {"requests": {"nvidia.com/gpu": "4"}}}]},
 "status": {"phase": "Succeeded"}},
{"metadata": {"name": "ws", "namespace": "obelisk"},
 "spec": {"nodeName": "g093", "containers": [{"resources": {"requests": {"nvidia.com/gpu": "8"}}}]},
 "status": {"phase": "Running"}}
]}`

func TestQueueNodesTable(t *testing.T) {
	out, err := queueNodesTable([]byte(testQueueNodes), []byte(testQueuePods))
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 5, out)
	// cordoned g264 has no free GPUs; g093 (not a node of the Queue) is not shown
	assert.Equal(t, "3 nodes, GPUs free: 13 of 24", lines[0])
	assert.Equal(t, []string{"NODE", "GPU", "(free/total)", "CPU", "FREE", "MEM", "FREE", "GPUS", "USED", "BY"}, strings.Fields(lines[1]))
	assert.Equal(t, []string{"g256", "6/8", "88.0", "448Gi", "obelisk:2"}, strings.Fields(lines[2]))
	// the ended pod uses nothing
	assert.Equal(t, []string{"g257", "7/8", "95.5", "511Gi", "randy:1"}, strings.Fields(lines[3]))
	assert.Equal(t, []string{"g264", "0/8", "104.0", "512Gi", "(cordoned)"}, strings.Fields(lines[4]))
	assert.NotContains(t, out, "g093")

	_, err = queueNodesTable([]byte(""), []byte(testQueuePods))
	assert.Error(t, err, "no output, as when kubectl fails")
}

func TestQueueJobsTable(t *testing.T) {
	out, err := queueJobsTable([]byte(testQueuePods))
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 4, out)
	assert.Equal(t, []string{"ENTRY", "RANK", "NODE", "PHASE", "STARTED"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"a", "g256", "Running"}, strings.Fields(lines[1]), "no rank label")
	assert.Equal(t, []string{"deepvision-ore00504-x", "0", "g257", "Running", "2026-12-18T11:00:00Z"}, strings.Fields(lines[2]))
	assert.Equal(t, []string{"deepvision-ore00506-y", "0", "-", "Pending"}, strings.Fields(lines[3]), "not on a node yet")

	out, err = queueJobsTable([]byte(`{"items": []}`))
	require.NoError(t, err)
	assert.Equal(t, "", out)
}
