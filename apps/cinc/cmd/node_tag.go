package cmd

import (
	"slices"

	cinc "github.com/cinc-project/cinc-api"
	"github.com/spf13/cobra"
)

// newNodeTagCmd builds the `cinc node tag` sub-group. Node tags live under the
// node's normal attributes; the cinc-api Node accessors (Tags/AddTags/
// RemoveTags/SetTags) own that storage detail. knife exposes add/remove/list;
// set rounds out the sub-noun with a wholesale replace.
func newNodeTagCmd() *cobra.Command {
	return newNodeListFieldCmd(nodeListField{
		use:   "tag",
		short: "Add, remove, set, or list a node's tags",
		entry: "<tag>",
		get:   (*cinc.Node).Tags,
		change: map[string]func(*cinc.Node, []string){
			"add":    func(n *cinc.Node, tags []string) { n.AddTags(tags...) },
			"remove": removeNodeTags,
			"set":    (*cinc.Node).SetTags,
		},
		shorts: map[string]string{
			"add":    "Add tags to a node",
			"remove": "Remove tags from a node",
			"set":    "Replace a node's tags",
			"list":   "List a node's tags",
		},
		examples: map[string]string{
			"add": `Add one or more tags to a node.
cinc node tag add web01 prod canary`,
			"remove": `Remove a tag from a node.
cinc node tag remove web01 canary`,
			"set": `Replace a node's tags entirely.
cinc node tag set web01 prod web`,
			"list": `Show a node's current tags.
cinc node tag list web01`,
		},
		now:       "Node %q tags are now: %s\n",
		nowEmpty:  "Node %q now has no tags\n",
		same:      "Node %q already has those tags, so there's nothing to change: %s\n",
		sameEmpty: "Node %q has no tags, so there's nothing to change\n",
	})
}

// removeNodeTags drops tags from n, leaving n untouched when it has none of
// them. RemoveTags would otherwise create an empty normal.tags on a node that
// had no tags, which Nodes.Modify sees as a change and saves with a
// full-node PUT. Nodes have no optimistic locking, so that needless save
// could overwrite a concurrent chef-client run. See
// https://github.com/cinc-project/cinc-api/issues/170.
func removeNodeTags(n *cinc.Node, tags []string) {
	current := n.Tags()
	if !slices.ContainsFunc(tags, func(t string) bool { return slices.Contains(current, t) }) {
		return
	}
	n.RemoveTags(tags...)
}
