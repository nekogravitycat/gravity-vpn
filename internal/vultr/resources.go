package vultr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
)

func (c *Catalog) Ubuntu(ctx context.Context) (int, error) {
	images, err := pages[image](ctx, c, "/os", "os")
	if err != nil {
		return 0, err
	}
	best, id := -1, 0
	for _, im := range images {
		if im.Family != "ubuntu" || im.Arch != "x64" || !ubuntu.MatchString(im.Name) {
			continue
		}
		patch := 0
		fmt.Sscanf(im.Name, "Ubuntu 26.04.%d", &patch)
		if patch > best {
			best, id = patch, im.ID
		}
	}
	if id == 0 {
		return 0, ErrUnavailable
	}
	return id, nil
}

type Resources struct {
	Instance, Firewall, IP string
}

var ErrOwnership = errors.New("resource ownership uncertain")

type instance struct {
	ID, Label string
	Tags      []string
	IP        string `json:"main_ip"`
	Firewall  string `json:"firewall_group_id"`
}
type group struct {
	ID, Description string
}

// Check both the unique deployment label and the state IDs. A conflicting
// label, changed association or another instance using the group blocks cleanup.
// Ownership must reflect the provider's current state, so these listings are
// always fetched fresh and never served from the catalog cache.
func (c *Catalog) Owned(ctx context.Context, label string, want Resources) (Resources, error) {
	instances, err := fetchPages[instance](ctx, c, "/instances", "instances")
	if err != nil {
		return Resources{}, err
	}
	groups, err := fetchPages[group](ctx, c, "/firewalls", "firewall_groups")
	if err != nil {
		return Resources{}, err
	}
	var found Resources
	for _, g := range groups {
		if g.Description == label || g.ID == want.Firewall {
			if g.ID == "" || g.ID != want.Firewall || g.Description != label || found.Firewall != "" {
				return Resources{}, ErrOwnership
			}
			found.Firewall = g.ID
		}
	}
	for _, i := range instances {
		if i.ID == want.Instance || i.Label == label || slices.Contains(i.Tags, label) || (i.Firewall != "" && i.Firewall == want.Firewall) {
			if i.ID == "" || i.ID != want.Instance || i.Label != label || !slices.Contains(i.Tags, label) || found.Instance != "" || i.Firewall != want.Firewall || found.Firewall == "" {
				return Resources{}, ErrOwnership
			}
			found.Instance, found.IP = i.ID, i.IP
		}
	}
	return found, nil
}

var safeID = regexp.MustCompile("^[a-zA-Z0-9-]+$")

func (c *Catalog) Absent(ctx context.Context, label string, want Resources) error {
	for path, id := range map[string]string{"/instances/": want.Instance, "/firewalls/": want.Firewall} {
		if id == "" {
			continue
		}
		if !safeID.MatchString(id) {
			return ErrOwnership
		}
		req, err := http.NewRequestWithContext(ctx, "GET", c.base+path+id, nil)
		if err != nil {
			return ErrUnavailable
		}
		req.Header.Set("Authorization", "Bearer "+c.key)
		res, err := c.client.Do(req)
		if err != nil {
			return ErrUnavailable
		}
		res.Body.Close()
		if res.StatusCode != 404 {
			return ErrOwnership
		}
	}
	_, err := c.Owned(ctx, label, Resources{})
	return err
}
