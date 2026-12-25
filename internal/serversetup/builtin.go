package serversetup

import (
	"encoding/json"

	"github.com/Phuzle/ferrybox/plugins"
)

// Builtin are the plugins that ferrybox comes with, in the order they run.
func Builtin() []Plugin {
	var all []Plugin
	for _, p := range plugins.All() {
		var out Plugin
		b, err := json.Marshal(p) // the same plugin.json on both sides
		if err == nil {
			err = json.Unmarshal(b, &out)
		}
		if err != nil {
			panic(err) // embedded files, which the tests load too
		}
		out.Hash = p.Hash()
		for _, name := range p.Files() {
			out.Files = append(out.Files, File{name, string(p.File(name))})
		}
		all = append(all, out)
	}
	return all
}
