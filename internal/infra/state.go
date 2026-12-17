package infra

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/nekogravitycat/gravity-vpn/internal/vultr"
)

// Reject extra resources and check every rule belongs to this deployment's
// group. Retain the last known IDs even after a partially successful destroy.
func state(dir, label string) (vultr.Resources, bool, error) {
	var known vultr.Resources
	path := filepath.Join(dir, "resources.json")
	b, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(b, &known) != nil {
			return known, false, uncertain
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return known, false, uncertain
	}
	data, err := os.ReadFile(filepath.Join(dir, "tofu", "terraform.tfstate"))
	if errors.Is(err, os.ErrNotExist) {
		return known, false, nil
	}
	var st struct {
		Version   int
		Resources []struct {
			Module, Mode, Type, Name string
			Instances                []struct {
				Attributes struct {
					ID, Label, Description string
					Firewall               string `json:"firewall_group_id"`
				}
			}
		}
	}
	if err != nil || json.Unmarshal(data, &st) != nil || st.Version != 4 || st.Resources == nil {
		return known, false, uncertain
	}
	rules := []string{}
	for _, res := range st.Resources {
		if res.Module != "module.vpn" || res.Mode != "managed" || len(res.Instances) != 1 {
			return known, false, uncertain
		}
		a := res.Instances[0].Attributes
		switch res.Type + "." + res.Name {
		case "vultr_instance.vpn":
			if a.ID == "" || a.Label != label || (known.Instance != "" && known.Instance != a.ID) {
				return known, false, uncertain
			}
			known.Instance = a.ID
			rules = append(rules, a.Firewall)
		case "vultr_firewall_group.vpn":
			if a.ID == "" || a.Description != label || (known.Firewall != "" && known.Firewall != a.ID) {
				return known, false, uncertain
			}
			known.Firewall = a.ID
		case "vultr_firewall_rule.vpn", "vultr_firewall_rule.ssh":
			rules = append(rules, a.Firewall)
		default:
			return known, false, uncertain
		}
	}
	for _, group := range rules {
		if group == "" || group != known.Firewall {
			return known, false, uncertain
		}
	}
	if len(st.Resources) > 0 {
		b, _ = json.Marshal(known)
		if err = os.WriteFile(path+".tmp", b, 0600); err != nil || os.Rename(path+".tmp", path) != nil {
			return known, false, uncertain
		}
	}
	return known, len(st.Resources) > 0, nil
}
