package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Input is everything read from the arguments, plus the reasons it can't be
// trusted, if any.
type Input struct {
	Objects   []*Object
	Files     []string
	Untrusted []string
}

func (in *Input) refuse(format string, args ...any) {
	in.Untrusted = append(in.Untrusted, fmt.Sprintf(format, args...))
}

func load(paths []string, stdin io.Reader) *Input {
	in := &Input{}
	for _, p := range paths {
		if p == "-" {
			data, err := io.ReadAll(stdin)
			if err != nil {
				in.refuse("can't read standard input: %v", err)
				continue
			}
			in.loadFile("<stdin>", data)
			continue
		}
		st, err := os.Stat(p)
		if err != nil {
			in.refuse("%s: %v", p, errors.Unwrap(err))
			continue
		}
		if !st.IsDir() {
			data, err := os.ReadFile(p)
			if err != nil {
				in.refuse("%s: %v", p, err)
				continue
			}
			in.loadFile(p, data)
			continue
		}
		var files []string
		_ = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				in.refuse("%s: %v", path, err)
				return nil
			}
			if d.IsDir() && path != p && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".yaml", ".yml", ".json":
				if !d.IsDir() {
					files = append(files, path)
				}
			}
			return nil
		})
		sort.Strings(files)
		if len(files) == 0 {
			in.refuse("%s: no .yaml, .yml or .json files in this directory", p)
		}
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				in.refuse("%s: %v", f, err)
				continue
			}
			in.loadFile(f, data)
		}
	}
	return in
}

func (in *Input) loadFile(name string, data []byte) {
	in.Files = append(in.Files, name)
	if len(bytes.TrimSpace(data)) == 0 {
		in.refuse("%s: the file is empty", name)
		return
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		in.refuse("%s: not a text file", name)
		return
	}
	if data[len(data)-1] != '\n' {
		in.refuse("%s: doesn't end with a newline, so it may have been cut off (helm, kustomize and kubectl always write one)", name)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	found := 0
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			in.refuse("%s: not valid YAML or JSON: %v", name, cleanYAMLError(err))
			return
		}
		if len(doc.Content) == 0 {
			continue
		}
		root := doc.Content[0]
		if root.Kind == yaml.ScalarNode && (root.Tag == "!!null" || root.Value == "") {
			continue
		}
		found += in.addNode(name, root)
	}
	if found == 0 && len(in.Untrusted) == 0 {
		in.refuse("%s: no Kubernetes objects in this file", name)
	}
}

func cleanYAMLError(err error) string {
	return strings.TrimPrefix(err.Error(), "yaml: ")
}

// addNode decodes one object, or the items of a List, and returns how many
// objects it added.
func (in *Input) addNode(file string, n *yaml.Node) int {
	if n.Kind != yaml.MappingNode {
		in.refuse("%s:%d: not a Kubernetes object (expected a mapping with apiVersion and kind)", file, n.Line)
		return 0
	}
	var raw struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
		Metadata   struct {
			Name         string            `yaml:"name"`
			GenerateName string            `yaml:"generateName"`
			Namespace    string            `yaml:"namespace"`
			Annotations  map[string]string `yaml:"annotations"`
		} `yaml:"metadata"`
		Spec   yaml.Node   `yaml:"spec"`
		Status yaml.Node   `yaml:"status"`
		Items  []yaml.Node `yaml:"items"`
	}
	if err := n.Decode(&raw); err != nil {
		in.refuse("%s:%d: can't read the object: %v", file, n.Line, cleanYAMLError(err))
		return 0
	}
	if raw.Kind == "" || raw.APIVersion == "" {
		in.refuse("%s:%d: not a Kubernetes object (no apiVersion or kind)", file, n.Line)
		return 0
	}
	if strings.HasSuffix(raw.Kind, "List") && raw.Items != nil {
		count := 0
		for i := range raw.Items {
			count += in.addNode(file, &raw.Items[i])
		}
		if count == 0 && len(raw.Items) > 0 {
			return 0
		}
		return count + boolInt(len(raw.Items) == 0)
	}
	name := raw.Metadata.Name
	if name == "" {
		name = raw.Metadata.GenerateName
	}
	if name == "" {
		in.refuse("%s:%d: %s has no metadata.name", file, n.Line, raw.Kind)
		return 0
	}
	in.Objects = append(in.Objects, &Object{
		APIVersion: raw.APIVersion,
		Kind:       raw.Kind,
		Metadata:   Meta{Name: name, Namespace: raw.Metadata.Namespace, Annotations: raw.Metadata.Annotations},
		Spec:       raw.Spec,
		Status:     raw.Status,
		File:       file,
		Line:       n.Line,
	})
	return 1
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
