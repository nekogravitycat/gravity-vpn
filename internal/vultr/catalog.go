package vultr

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

var ErrUnavailable = errors.New("catalog unavailable")
var ErrRegion = errors.New("invalid region")
var regionID = regexp.MustCompile("^[a-z0-9-]+$")
var ubuntu = regexp.MustCompile(`^Ubuntu 26\.04(\.[0-9]+)? LTS x64$`)

type Region struct {
	ID           string   `json:"id"`
	City         string   `json:"city"`
	Country      string   `json:"country"`
	Connectivity []string `json:"connectivity,omitempty"`
}

type Plan struct {
	ID        string   `json:"id"`
	Type      string   `json:"type"`
	Locations []string `json:"locations"`
	OnDemand  bool     `json:"deploy_ondemand"`
	CPU       int      `json:"vcpu_count"`
	RAM       int      `json:"ram"`
	Disk      int      `json:"disk"`
	Cost      float64  `json:"monthly_cost"`
}

type image struct {
	Name, Arch, Family string
	ID                 int
}

// TTL is how long successful provider catalog responses are reused.
const TTL = 10 * time.Minute

type entry struct {
	done  chan struct{}
	at    time.Time
	value any
	err   error
}

type Catalog struct {
	base, key string
	client    *http.Client
	slots     chan struct{}
	now       func() time.Time
	mu        sync.Mutex
	cache     map[string]*entry
}

func New(key string) *Catalog {
	return &Catalog{base: "https://api.vultr.com/v2", key: key, client: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, slots: make(chan struct{}, 4), now: time.Now, cache: map[string]*entry{}}
}

// pages returns a cached copy of a listing, sharing one provider request
// between concurrent callers. Failures are never cached.
func pages[T any](ctx context.Context, c *Catalog, path, field string) ([]T, error) {
	c.mu.Lock()
	e := c.cache[path]
	if e == nil || (e.done == nil && c.now().Sub(e.at) >= TTL) {
		e = &entry{done: make(chan struct{})}
		c.cache[path] = e
		go func() {
			// A caller that leaves must not fail the others waiting on this request.
			value, err := fetchPages[T](context.WithoutCancel(ctx), c, path, field)
			c.mu.Lock()
			e.value, e.err, e.at = value, err, c.now()
			done := e.done
			e.done = nil
			if err != nil && c.cache[path] == e {
				delete(c.cache, path)
			}
			c.mu.Unlock()
			close(done)
		}()
	}
	done := e.done
	c.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ErrUnavailable
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e.err != nil {
		return nil, e.err
	}
	return slices.Clone(e.value.([]T)), nil
}

func fetchPages[T any](ctx context.Context, c *Catalog, path, field string) ([]T, error) {
	out := []T{}
	cursor := ""
	seen := map[string]bool{}
	for {
		if seen[cursor] {
			return nil, ErrUnavailable
		}
		seen[cursor] = true
		query := url.Values{"per_page": {"500"}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		req, err := http.NewRequestWithContext(ctx, "GET", c.base+path+"?"+query.Encode(), nil)
		if err != nil {
			return nil, ErrUnavailable
		}
		if c.key != "" {
			req.Header.Set("Authorization", "Bearer "+c.key)
		}
		data, err := c.fetch(req)
		if err != nil {
			return nil, err
		}
		var batch []T
		if json.Unmarshal(data[field], &batch) != nil || batch == nil {
			return nil, ErrUnavailable
		}
		out = append(out, batch...)
		var meta struct{ Links struct{ Next string } }
		if val, ok := data["meta"]; ok && json.Unmarshal(val, &meta) != nil {
			return nil, ErrUnavailable
		}
		cursor = meta.Links.Next
		if cursor == "" {
			return out, nil
		}
	}
}

func (c *Catalog) fetch(req *http.Request) (map[string]json.RawMessage, error) {
	select {
	case c.slots <- struct{}{}:
	case <-req.Context().Done():
		return nil, ErrUnavailable
	}
	defer func() { <-c.slots }()
	res, err := c.client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, ErrUnavailable
	}
	var data map[string]json.RawMessage
	body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil || json.Unmarshal(body, &data) != nil {
		return nil, ErrUnavailable
	}
	return data, nil
}

func (c *Catalog) inventory(ctx context.Context) ([]Plan, error) {
	images, err := pages[image](ctx, c, "/os", "os")
	if err != nil {
		return nil, err
	}
	for _, im := range images {
		if im.Arch == "x64" && im.Family == "ubuntu" && ubuntu.MatchString(im.Name) {
			return pages[Plan](ctx, c, "/plans", "plans")
		}
	}
	return []Plan{}, nil
}

func (c *Catalog) available(ctx context.Context, r Region, plans []Plan) ([]Plan, error) {
	out := []Plan{}
	if !regionID.MatchString(r.ID) {
		return nil, ErrUnavailable
	}
	if r.Connectivity != nil && !slices.Contains(r.Connectivity, "public_ip") {
		return out, nil
	}
	for _, p := range plans {
		if p.OnDemand && slices.Contains(p.Locations, r.ID) &&
			p.Type == "vc2" &&
			!strings.HasSuffix(p.ID, "-v6") && !strings.HasSuffix(p.ID, "-free") {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return out, nil
	}
	slices.SortStableFunc(out, func(a, b Plan) int { return cmp.Compare(a.Cost, b.Cost) })
	ids, err := pages[string](ctx, c, "/regions/"+r.ID+"/availability", "available_plans")
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(out, func(p Plan) bool { return !slices.Contains(ids, p.ID) }), nil
}

func (c *Catalog) Plans(ctx context.Context, id string) ([]Plan, error) {
	if !regionID.MatchString(id) {
		return nil, ErrRegion
	}
	regions, err := pages[Region](ctx, c, "/regions", "regions")
	if err != nil {
		return nil, err
	}
	for _, r := range regions {
		if r.ID == id {
			plans, err := c.inventory(ctx)
			if err != nil {
				return nil, err
			}
			return c.available(ctx, r, plans)
		}
	}
	return nil, ErrRegion
}

func (c *Catalog) Regions(ctx context.Context) ([]Region, error) {
	regions, err := pages[Region](ctx, c, "/regions", "regions")
	if err != nil {
		return nil, err
	}
	plans, err := c.inventory(ctx)
	if err != nil {
		return nil, err
	}
	// Share the plan list across regions, but check each region's actual capacity.
	var wg sync.WaitGroup
	results := make([]bool, len(regions))
	failures := make([]error, len(regions))
	for i, r := range regions {
		wg.Go(func() {
			available, err := c.available(ctx, r, plans)
			results[i], failures[i] = len(available) > 0, err
		})
	}
	wg.Wait()
	out := []Region{}
	for i, r := range regions {
		if failures[i] != nil {
			return nil, failures[i]
		}
		if results[i] {
			out = append(out, r)
		}
	}
	return out, nil
}
