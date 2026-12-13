package cmd

// helpEx is one worked example in a command's long help. Fail marks an
// example that shows a failure scenario and how to recover from it.
type helpEx struct {
	Cmd  string
	Note string
	Fail bool
}

// helpSpec is the hand-written part of a command's long help. Everything that
// can be derived (flags, exit codes, JSON shape, related error fixes) is
// generated from the command tree, capSpecs and the error catalog by
// renderHelp (helpsys.go), so the manual cannot drift from the code.
type helpSpec struct {
	Long        string   // used only when the command has no Long of its own
	When        string   // when to use it
	Prereqs     []string // prerequisites
	SideEffects []string // what it mutates
	Undo        string   // how to undo
	Examples    []helpEx
	Errors      map[string]string // extra: code -> situation-specific fix
	See         []string          // related commands/topics
}

var helpSpecs = map[string]helpSpec{}

func regHelp(path string, h helpSpec) { helpSpecs[path] = h }
func regSpec(path string, s capSpec)  { capSpecs[path] = s }
