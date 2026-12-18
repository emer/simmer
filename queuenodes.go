// Copyright (c) 2026, Cogent Core. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
)

// kubeNode is the part of a node in the kubectl get nodes -o json output
// that [queueNodesTable] uses.
type kubeNode struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Unschedulable bool `json:"unschedulable"`
	} `json:"spec"`
	Status struct {
		Allocatable map[string]string `json:"allocatable"`
	} `json:"status"`
}

// kubePod is the part of a pod in the kubectl get pods -o json output that
// [queueNodesTable] and [queueJobsTable] use.
type kubePod struct {
	Metadata struct {
		Name      string            `json:"name"`
		Namespace string            `json:"namespace"`
		Labels    map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		NodeName   string `json:"nodeName"`
		Containers []struct {
			Resources struct {
				Requests map[string]string `json:"requests"`
			} `json:"resources"`
		} `json:"containers"`
	} `json:"spec"`
	Status struct {
		Phase     string `json:"phase"`
		StartTime string `json:"startTime"`
	} `json:"status"`
}

// kubeList is a list of items in the kubectl get -o json output.
type kubeList[T any] struct {
	Items []T `json:"items"`
}

// kubeQuantity returns the value of the given Kubernetes resource quantity,
// such as 500m, 8, 2Gi or 1056305784Ki, or 0 if it is not valid.
func kubeQuantity(q string) float64 {
	units := []struct {
		suffix string
		mult   float64
	}{
		{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40}, {"Pi", 1 << 50},
		{"m", 1e-3}, {"k", 1e3}, {"M", 1e6}, {"G", 1e9}, {"T", 1e12}, {"P", 1e15},
	}
	mult := 1.0
	for _, u := range units {
		if strings.HasSuffix(q, u.suffix) {
			q, mult = strings.TrimSuffix(q, u.suffix), u.mult
			break
		}
	}
	v, err := strconv.ParseFloat(q, 64)
	if err != nil {
		return 0
	}
	return v * mult
}

// formatGi returns the given number of bytes in Gi.
func formatGi(b float64) string {
	return strconv.FormatFloat(b/(1<<30), 'f', 0, 64) + "Gi"
}

// queueNodesTable returns a table of the given nodes (the nodes of a pool
// of the Queue), with the given pods of all namespaces: the free and total
// GPUs, the free CPUs and memory of each node, and the GPUs that each
// namespace uses on it, with a summary line first. The pods that ended
// (Succeeded or Failed) use nothing.
func queueNodesTable(nodesJSON, podsJSON []byte) (string, error) {
	var nodes kubeList[kubeNode]
	var pods kubeList[kubePod]
	if err := json.Unmarshal(nodesJSON, &nodes); err != nil {
		return "", fmt.Errorf("nodes: %w", err)
	}
	if err := json.Unmarshal(podsJSON, &pods); err != nil {
		return "", fmt.Errorf("pods: %w", err)
	}
	type use struct {
		gpu, cpu, mem float64
		byNS          map[string]float64
	}
	used := map[string]*use{}
	for _, p := range pods.Items {
		if p.Spec.NodeName == "" || p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed" {
			continue
		}
		u := used[p.Spec.NodeName]
		if u == nil {
			u = &use{byNS: map[string]float64{}}
			used[p.Spec.NodeName] = u
		}
		for _, c := range p.Spec.Containers {
			rq := c.Resources.Requests
			g := kubeQuantity(rq["nvidia.com/gpu"])
			u.gpu += g
			u.cpu += kubeQuantity(rq["cpu"])
			u.mem += kubeQuantity(rq["memory"])
			if g > 0 {
				u.byNS[p.Metadata.Namespace] += g
			}
		}
	}
	slices.SortFunc(nodes.Items, func(a, b kubeNode) int {
		return strings.Compare(a.Metadata.Name, b.Metadata.Name)
	})
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tGPU (free/total)\tCPU FREE\tMEM FREE\tGPUS USED BY")
	var free, total float64
	for _, n := range nodes.Items {
		al := n.Status.Allocatable
		u := used[n.Metadata.Name]
		if u == nil {
			u = &use{}
		}
		tg := kubeQuantity(al["nvidia.com/gpu"])
		fg := max(tg-u.gpu, 0)
		by := ""
		for _, ns := range slices.Sorted(maps.Keys(u.byNS)) {
			by += fmt.Sprintf("%s:%g ", ns, u.byNS[ns])
		}
		if n.Spec.Unschedulable {
			by += "(cordoned)"
			fg = 0
		}
		free += fg
		total += tg
		fmt.Fprintf(tw, "%s\t%g/%g\t%.1f\t%s\t%s\n", n.Metadata.Name, fg, tg, max(kubeQuantity(al["cpu"])-u.cpu, 0), formatGi(max(kubeQuantity(al["memory"])-u.mem, 0)), strings.TrimSpace(by))
	}
	tw.Flush()
	return fmt.Sprintf("%d nodes, GPUs free: %g of %g\n", len(nodes.Items), free, total) + b.String(), nil
}

// queueJobsTable returns a table of the workers of the Queue Entries in
// the given pods (of the namespace of the jobs), with the node of each,
// for those that did not end, or "" if there are none.
func queueJobsTable(podsJSON []byte) (string, error) {
	var pods kubeList[kubePod]
	if err := json.Unmarshal(podsJSON, &pods); err != nil {
		return "", err
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ENTRY\tRANK\tNODE\tPHASE\tSTARTED")
	n := 0
	items := pods.Items
	slices.SortFunc(items, func(a, b kubePod) int {
		return strings.Compare(a.Metadata.Name, b.Metadata.Name)
	})
	for _, p := range items {
		entry := p.Metadata.Labels["astera.org/queue-entry"]
		if entry == "" || p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed" {
			continue
		}
		node := p.Spec.NodeName
		if node == "" {
			node = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", entry, p.Metadata.Labels["batch.kubernetes.io/job-completion-index"], node, p.Status.Phase, p.Status.StartTime)
		n++
	}
	tw.Flush()
	if n == 0 {
		return "", nil
	}
	return b.String(), nil
}
