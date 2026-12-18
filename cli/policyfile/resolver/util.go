package resolver

import (
	"regexp"
	"sort"
	"strings"

	"github.com/cinc-project/cinc-cli/cli/policyfile/rubyeval"
)

// runListWrapperRE matches a run_list item wrapped as recipe[...] or role[...].
var runListWrapperRE = regexp.MustCompile(`^(recipe|role)\[(.+)\]$`)

// The forms Chef::RunList::RunListItem parses a run_list string with.
var (
	qualifiedRecipeRE = regexp.MustCompile(`^recipe\[([^\]@]+)(@([0-9]+(\.[0-9]+){1,2}))?\]$`)
	qualifiedRoleRE   = regexp.MustCompile(`^role\[([^\]]+)\]$`)
	versionedRecipeRE = regexp.MustCompile(`^([^@]+)(@([0-9]+(\.[0-9]+){1,2}))$`)
)

// runListItemKey is what makes two run_list items equal to chef:
// Chef::RunList::RunListItem#== compares type, name and version.
type runListItemKey struct{ typ, name, version string }

func parseRunListItemKey(item string) runListItemKey {
	if m := qualifiedRecipeRE.FindStringSubmatch(item); m != nil {
		return runListItemKey{"recipe", m[1], m[3]}
	}
	if m := qualifiedRoleRE.FindStringSubmatch(item); m != nil {
		return runListItemKey{"role", m[1], ""}
	}
	if m := versionedRecipeRE.FindStringSubmatch(item); m != nil {
		return runListItemKey{"recipe", m[1], m[3]}
	}
	return runListItemKey{"recipe", item, ""}
}

// dedupeRunList drops every item equal to one already in the list, keeping
// the first, the way chef builds the lock's run lists with Chef::RunList#<<.
// "app" and "recipe[app]" are the same item; "app" and "app::default" are not,
// even though both lock as recipe[app::default].
func dedupeRunList(items []string) []string {
	seen := make(map[runListItemKey]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		key := parseRunListItemKey(item)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	return out
}

// normalizeRunList rewrites run_list items into chef's locked recipe[...] form,
// mirroring PolicyfileCompiler#normalize_recipe: the qualifier and any @version
// are stripped to the bare name, a recipe without "::" gets "::default"
// appended, and the result is wrapped as "recipe[<name>]". It returns a slice
// of strings as `any` values for direct use in the lock object.
func normalizeRunList(items []string) []any {
	strs := normalizeRunListStrings(items)
	out := make([]any, len(strs))
	for i, s := range strs {
		out[i] = s
	}
	return out
}

// normalizeRunListStrings is normalizeRunList but typed as []string, for
// building the canonical revision string.
func normalizeRunListStrings(items []string) []string {
	items = dedupeRunList(items)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, "recipe["+recipeName(item)+"]")
	}
	return out
}

// recipeName extracts the fully-qualified recipe name (cookbook::recipe) from a
// run_list item, appending "::default" when the item names only a cookbook.
func recipeName(item string) string {
	name := runListItemName(item)
	if !strings.Contains(name, "::") {
		name += "::default"
	}
	return name
}

// runListItemName strips a recipe[...] / role[...] wrapper and any @version
// suffix from a run_list item, mirroring Chef::RunList::RunListItem#name.
func runListItemName(item string) string {
	s := item
	if m := runListWrapperRE.FindStringSubmatch(s); m != nil {
		s = m[2]
	}
	if i := strings.IndexByte(s, '@'); i >= 0 {
		s = s[:i]
	}
	return s
}

// runListCookbookName returns the cookbook a run_list item maps to (the part
// before "::"). chef does not special-case roles in a Policyfile run_list — a
// role[web] item yields a cookbook demand "web" exactly as recipe[web] would —
// so neither do we, which keeps resolution (and its failure modes) identical.
func runListCookbookName(item string) string {
	name := runListItemName(item)
	if before, _, ok := strings.Cut(name, "::"); ok {
		return before
	}
	return name
}

func sortedCookbookNames(m map[string]rubyeval.CookbookSpec) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedStringKeys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedVersionKeys(m map[string]Version) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// sortJSONObjectKeys sorts an object's key order lexically in place, matching
// chef's `.sort.to_h` on the dependencies map.
func sortJSONObjectKeys(o *jsonObject) {
	sort.Strings(o.keys)
}
