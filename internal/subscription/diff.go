package subscription

import (
	"errors"
	"maps"
	"reflect"
	"slices"

	"gopkg.in/yaml.v3"
)

// Diff describes content changes without exposing configuration values.
type Diff struct {
	Changed    bool
	Unreadable bool
	Sections   []SectionDiff
	Other      []string
}

type SectionDiff struct {
	Key                      string
	Added, Removed, Changed  []string
	Reordered                bool
	Before, After            int
	RulesAdded, RulesRemoved int
}

func compare(previous, candidate []byte) (Diff, error) {
	var before, after map[string]any
	if err := yaml.Unmarshal(candidate, &after); err != nil {
		return Diff{}, errors.New("cannot compare downloaded subscription configuration")
	}
	diff := Diff{}
	if previous != nil {
		if err := yaml.Unmarshal(previous, &before); err != nil || len(before) == 0 {
			diff.Unreadable = true
		}
	}
	diff.Changed = !reflect.DeepEqual(before, after)
	if !diff.Changed || diff.Unreadable {
		return diff, nil
	}

	for _, key := range []string{"proxies", "proxy-groups", "proxy-providers", "rule-providers", "rules"} {
		old, wasPresent := before[key]
		newValue, isPresent := after[key]
		if wasPresent == isPresent && reflect.DeepEqual(old, newValue) {
			continue
		}
		section := SectionDiff{Key: key}
		if key == "rules" {
			oldRules, _ := old.([]any)
			newRules, _ := newValue.([]any)
			section.Before, section.After = len(oldRules), len(newRules)
			section.RulesAdded, section.RulesRemoved = ruleChanges(oldRules, newRules)
			section.Reordered = section.Before > 0 && section.RulesAdded == 0 && section.RulesRemoved == 0
		} else {
			section = compareNamed(key, old, newValue)
		}
		diff.Sections = append(diff.Sections, section)
	}
	keys := make(map[string]struct{}, len(before)+len(after))
	for key := range before {
		keys[key] = struct{}{}
	}
	for key := range after {
		keys[key] = struct{}{}
	}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		switch key {
		case "proxies", "proxy-groups", "proxy-providers", "rule-providers", "rules":
			continue
		}
		_, wasPresent := before[key]
		_, isPresent := after[key]
		if wasPresent != isPresent || !reflect.DeepEqual(before[key], after[key]) {
			diff.Other = append(diff.Other, key)
		}
	}
	return diff, nil
}

func ruleChanges(before, after []any) (added, removed int) {
	counts := make(map[string]int, len(before))
	for _, rule := range before {
		if text, ok := rule.(string); ok {
			counts[text]++
		}
	}
	removed = len(before)
	for _, rule := range after {
		if text, ok := rule.(string); ok && counts[text] > 0 {
			counts[text]--
			removed--
		} else {
			added++
		}
	}
	return added, removed
}

func compareNamed(key string, old, newValue any) SectionDiff {
	section := SectionDiff{Key: key}
	before, oldOrder, oldOK := namedEntries(old)
	after, newOrder, newOK := namedEntries(newValue)
	if !oldOK || !newOK {
		return section
	}
	for _, name := range slices.Sorted(maps.Keys(before)) {
		value, present := after[name]
		switch {
		case !present:
			section.Removed = append(section.Removed, name)
		case !reflect.DeepEqual(before[name], value):
			section.Changed = append(section.Changed, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(after)) {
		if _, present := before[name]; !present {
			section.Added = append(section.Added, name)
		}
	}
	section.Reordered = !slices.Equal(existingNames(oldOrder, after), existingNames(newOrder, before))
	return section
}

func namedEntries(value any) (map[string]any, []string, bool) {
	switch entries := value.(type) {
	case nil:
		return nil, nil, true
	case map[string]any:
		return entries, nil, true
	case []any:
		named := make(map[string]any, len(entries))
		order := make([]string, 0, len(entries))
		for _, entry := range entries {
			fields, _ := entry.(map[string]any)
			name, _ := fields["name"].(string)
			if _, duplicate := named[name]; duplicate || name == "" {
				return nil, nil, false
			}
			named[name] = entry
			order = append(order, name)
		}
		return named, order, true
	default:
		return nil, nil, false
	}
}

func existingNames(order []string, entries map[string]any) []string {
	var names []string
	for _, name := range order {
		if _, ok := entries[name]; ok {
			names = append(names, name)
		}
	}
	return names
}
