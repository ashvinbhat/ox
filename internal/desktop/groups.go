package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// configFile is the desktop app's own settings, beside the threads' folder.
// Its sidebar groups are under preferences.epitaxyPrefs: each scope (an
// account and org) names its groups and assigns threads ("code:local_…")
// to them by id.
const configFile = "claude_desktop_config.json"

type appConfig struct {
	Preferences struct {
		Epitaxy struct {
			Scopes map[string]groupScope `json:"dframe-group-scopes"`
		} `json:"epitaxyPrefs"`
	} `json:"preferences"`
}

type groupScope struct {
	Groups []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"groups"`
	Assignments map[string]string `json:"assignments"`
}

// Groups reads which sidebar group each thread sits in, by thread id
// (local_…), from the app's settings next to dir (DefaultDir). Read-only;
// the format is the app's own, so anything missing or unreadable is no
// groups.
func Groups(dir string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(dir), configFile))
	if err != nil {
		return out
	}
	var cfg appConfig
	if json.Unmarshal(b, &cfg) != nil {
		return out
	}
	for _, sc := range cfg.Preferences.Epitaxy.Scopes {
		names := map[string]string{}
		for _, g := range sc.Groups {
			names[g.ID] = g.Name
		}
		for key, gid := range sc.Assignments {
			id, ok := strings.CutPrefix(key, "code:")
			if name := names[gid]; ok && name != "" && strings.HasPrefix(id, "local_") {
				out[id] = name
			}
		}
	}
	return out
}
