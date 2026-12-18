package api

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/modeldock/modeldock/internal/model"
)

type ggufGroup struct {
	Quant string `json:"quantization"`
	Path  string `json:"path"
 "fmt"`
	Size  int64 `json:"sizeBytes"`
	Parts int   `json:"parts"`
	files []model.File
}

var ggufName = regexp.MustCompile(`(?i)(?:^|[._-])(IQ[1-8]_[A-Z0-9_]+|TQ[1-2]_[A-Z0-9_]+|MXFP[0-9]+|BF16|Q[2-8](?:_[A-Z0-9_]+)?|F16|F32)(?:-([0-9]{5})-of-([0-9]{5}))?\.gguf$`)

// Prefer root weights over archived variants. Never mix paths or advertise partial sets.
func ggufGroups(files []model.File) []ggufGroup {
	byQuant := map[string][]model.File{}
	for _, f := range files {
		name := path.Base(f.Path)
		match := ggufName.FindStringSubmatch(name)
		if match == nil || strings.Contains(strings.ToLower(name), "mmproj") {
			continue
		}
		q := strings.ToUpper(match[1])
		current := byQuant[q]
		root := path.Dir(f.Path) == "."
		if len(current) > 0 && root != (path.Dir(current[0].Path) == ".") {
			if !root {
				continue
			}
			current = nil
		}
		byQuant[q] = append(current, f)
	}
	groups := make([]ggufGroup, 0, len(byQuant))
	for q, set := range byQuant {
		slices.SortFunc(set, func(a, b model.File) int { return strings.Compare(a.Path, b.Path) })
		first := set[0].Path
		match := ggufName.FindStringSubmatch(path.Base(first))
		parts := 1
		if match[2] != "" {
			parts, _ = strconv.Atoi(match[3])
		}
		if parts != len(set) {
			continue
		}
		group := ggufGroup{Quant: q, Path: first, Parts: parts, files: set}
		complete, known := true, true
		for i, f := range set {
			if match[2] != "" {
				suffix := "-" + match[2] + "-of-" + match[3] + path.Ext(first)
				prefix := strings.TrimSuffix(first, suffix)
				expected := fmt.Sprintf("%s-%05d-of-%05d%s", prefix, i+1, parts, path.Ext(first))
				if f.Path != expected {
					complete = false
					break
				}
			}
			if f.Size <= 0 {
				known = false
			}
			group.Size += f.Size
		}
		if !known {
			group.Size = 0
		}
		if complete {
			groups = append(groups, group)
		}
	}
	slices.SortFunc(groups, func(a, b ggufGroup) int { return strings.Compare(a.Quant, b.Quant) })
	return groups
}
