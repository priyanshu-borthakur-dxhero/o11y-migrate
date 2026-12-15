package newrelic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"o11y-migrate/internal/model"
)

// RawSink receives every raw API response page. *snapshot.Writer satisfies it.
// A nil sink is allowed.
type RawSink interface {
	WriteRaw(name string, data []byte) error
}

// entityKinds are the entitySearch slices Discover captures.
var entityKinds = []struct{ label, filter string }{
	{"apm", "domain = 'APM' AND type = 'APPLICATION'"},
	{"host", "domain = 'INFRA' AND type = 'HOST'"},
	{"browser", "domain = 'BROWSER' AND type = 'APPLICATION'"},
	{"dashboard", "domain = 'VIZ' AND type = 'DASHBOARD'"},
	{"workload", "domain = 'NR1' AND type = 'WORKLOAD'"},
}

type discoverer struct {
	ctx  context.Context
	c    *Client
	acct int64
	sink RawSink
	// permalinks maps entity GUID -> UI link, filled by entities().
	permalinks map[string]string
}

// Discover reads the account and returns the normalised inventory. Every raw
// response page is passed to sink before it is interpreted. The caller writes
// the inventory and finalises the snapshot.
func Discover(ctx context.Context, c *Client, accountID int64, sink RawSink) (*model.Inventory, error) {
	d := &discoverer{ctx: ctx, c: c, acct: accountID, sink: sink}
	inv := &model.Inventory{
		Source:       "newrelic",
		Region:       c.Region,
		AccountID:    accountID,
		CapturedAt:   c.now(),
		Entities:     []model.Entity{},
		Dashboards:   []model.Dashboard{},
		Policies:     []model.AlertPolicy{},
		Rules:        []model.AlertRule{},
		Workflows:    []model.Workflow{},
		Destinations: []model.NotifyTarget{},
	}

	dashGUIDs, err := d.entities(inv)
	if err != nil {
		return nil, err
	}
	for _, g := range dashGUIDs {
		dash, err := d.dashboard(g)
		if err != nil {
			return nil, err
		}
		if dash != nil {
			inv.Dashboards = append(inv.Dashboards, *dash)
		}
	}
	if err := d.policies(inv); err != nil {
		return nil, err
	}
	if err := d.conditions(inv); err != nil {
		return nil, err
	}
	if err := d.notifications(inv); err != nil {
		return nil, err
	}
	d.sortInventory(inv)
	return inv, nil
}

func (d *discoverer) save(label string, page int, raw []byte) error {
	if d.sink == nil {
		return nil
	}
	if err := d.sink.WriteRaw(fmt.Sprintf("%s-%03d", label, page), raw); err != nil {
		return fmt.Errorf("save raw %s page %d: %w", label, page, err)
	}
	return nil
}

// paged runs a cursor-paged query (cursor variable "cursor"), saving each raw
// page; use decodes a page and returns its nextCursor.
func (d *discoverer) paged(label, query string, vars map[string]any, use func(*Response) (string, error)) error {
	return d.c.Paginate(d.ctx, query, vars, "cursor", func(page int, resp *Response, qerr error) (string, error) {
		if err := d.save(label, page, resp.Raw); err != nil {
			return "", err
		}
		if qerr != nil {
			return "", fmt.Errorf("%s page %d: %w", label, page, qerr)
		}
		return use(resp)
	})
}

func (d *discoverer) acctVars() map[string]any { return map[string]any{"accountId": d.acct} }

// ---- entities ---------------------------------------------------------------

type tagJSON struct {
	Key    string   `json:"key"`
	Values []string `json:"values"`
}

type entitySearchData struct {
	Actor struct {
		EntitySearch struct {
			Results struct {
				NextCursor *string `json:"nextCursor"`
				Entities   []struct {
					GUID       string    `json:"guid"`
					Name       string    `json:"name"`
					EntityType string    `json:"entityType"`
					Domain     string    `json:"domain"`
					Permalink  string    `json:"permalink"`
					Tags       []tagJSON `json:"tags"`
					// Set only on the per-page child entities New Relic creates for dashboards.
					DashboardParentGUID string `json:"dashboardParentGuid"`
				} `json:"entities"`
			} `json:"results"`
		} `json:"entitySearch"`
	} `json:"actor"`
}

// entities fills inv.Entities and returns the dashboard GUIDs found.
func (d *discoverer) entities(inv *model.Inventory) ([]string, error) {
	var dashGUIDs []string
	seen := map[string]bool{}
	d.permalinks = map[string]string{}
	for _, k := range entityKinds {
		vars := map[string]any{"query": fmt.Sprintf("accountId = %d AND %s", d.acct, k.filter)}
		err := d.paged("entitySearch-"+k.label, qEntitySearch, vars, func(r *Response) (string, error) {
			var data entitySearchData
			if err := r.Decode(&data); err != nil {
				return "", err
			}
			res := data.Actor.EntitySearch.Results
			for _, e := range res.Entities {
				if seen[e.GUID] {
					continue
				}
				seen[e.GUID] = true
				if k.label == "dashboard" && e.DashboardParentGUID != "" {
					continue // per-page child of a dashboard; the parent already carries every page
				}
				d.permalinks[e.GUID] = e.Permalink
				ent := model.Entity{GUID: e.GUID, Name: e.Name, Type: e.EntityType, Domain: e.Domain, Permalink: e.Permalink}
				if len(e.Tags) > 0 {
					ent.Tags = map[string][]string{}
					for _, t := range e.Tags {
						ent.Tags[t.Key] = t.Values
					}
				}
				inv.Entities = append(inv.Entities, ent)
				if k.label == "dashboard" {
					dashGUIDs = append(dashGUIDs, e.GUID)
				}
			}
			return deref(res.NextCursor), nil
		})
		if err != nil {
			return nil, err
		}
	}
	return dashGUIDs, nil
}

// ---- dashboards -------------------------------------------------------------

type dashboardData struct {
	Actor struct {
		Entity *struct {
			GUID        string `json:"guid"`
			Name        string `json:"name"`
			Description string `json:"description"`
			Pages       []struct {
				GUID        string `json:"guid"`
				Name        string `json:"name"`
				Description string `json:"description"`
				Widgets     []struct {
					ID            string `json:"id"`
					Title         string `json:"title"`
					Visualization struct {
						ID string `json:"id"`
					} `json:"visualization"`
					Layout struct {
						Column int `json:"column"`
						Row    int `json:"row"`
						Width  int `json:"width"`
						Height int `json:"height"`
					} `json:"layout"`
					RawConfiguration json.RawMessage `json:"rawConfiguration"`
				} `json:"widgets"`
			} `json:"pages"`
			Variables []struct {
				Name                string `json:"name"`
				Title               string `json:"title"`
				Type                string `json:"type"`
				IsMultiSelection    bool   `json:"isMultiSelection"`
				ReplacementStrategy string `json:"replacementStrategy"`
				DefaultValues       []struct {
					Value struct {
						String string `json:"string"`
					} `json:"value"`
				} `json:"defaultValues"`
				Items []struct {
					Title string `json:"title"`
					Value string `json:"value"`
				} `json:"items"`
				NRQLQuery *struct {
					AccountIDs []int64 `json:"accountIds"`
					Query      string  `json:"query"`
				} `json:"nrqlQuery"`
			} `json:"variables"`
		} `json:"entity"`
	} `json:"actor"`
}

// rawWidgetConfig is the part of a widget's rawConfiguration the model lifts
// out. NR has used both accountId (single) and accountIds (list) per query.
type rawWidgetConfig struct {
	NRQLQueries []struct {
		AccountID  int64   `json:"accountId"`
		AccountIDs []int64 `json:"accountIds"`
		Query      string  `json:"query"`
	} `json:"nrqlQueries"`
	Text string `json:"text"`
}

// dashboard fetches one dashboard. A dashboard the key cannot read (GraphQL
// error) is skipped with a warning rather than aborting the whole discovery;
// its raw reply is still saved.
func (d *discoverer) dashboard(guid string) (*model.Dashboard, error) {
	resp, err := d.c.Query(d.ctx, qDashboard, map[string]any{"guid": guid})
	if resp != nil {
		if serr := d.save("dashboard-"+guid, 1, resp.Raw); serr != nil {
			return nil, serr
		}
	}
	if err != nil {
		var ge *GraphQLError
		if errors.As(err, &ge) {
			d.c.logf("skipping dashboard %s: %v", guid, err)
			return nil, nil
		}
		return nil, fmt.Errorf("dashboard %s: %w", guid, err)
	}
	var data dashboardData
	if err := resp.Decode(&data); err != nil {
		return nil, err
	}
	e := data.Actor.Entity
	if e == nil {
		d.c.logf("skipping dashboard %s: entity not returned", guid)
		return nil, nil
	}
	dash := &model.Dashboard{GUID: e.GUID, Name: e.Name, Description: e.Description, Permalink: d.permalinks[e.GUID], Pages: []model.Page{}}
	for _, p := range e.Pages {
		page := model.Page{GUID: p.GUID, Name: p.Name, Description: p.Description, Widgets: []model.Widget{}}
		for _, w := range p.Widgets {
			mw := model.Widget{
				ID: w.ID, Title: w.Title, Visualization: w.Visualization.ID,
				Layout: model.Layout{Column: w.Layout.Column, Row: w.Layout.Row, Width: w.Layout.Width, Height: w.Layout.Height},
			}
			if len(w.RawConfiguration) > 0 && string(w.RawConfiguration) != "null" {
				mw.RawConfig = w.RawConfiguration
				var rc rawWidgetConfig
				if json.Unmarshal(w.RawConfiguration, &rc) == nil {
					for _, q := range rc.NRQLQueries {
						ids := q.AccountIDs
						if len(ids) == 0 && q.AccountID != 0 {
							ids = []int64{q.AccountID}
						}
						mw.Queries = append(mw.Queries, model.Query{AccountIDs: ids, NRQL: q.Query})
					}
					mw.Markdown = rc.Text
				}
			}
			page.Widgets = append(page.Widgets, mw)
		}
		dash.Pages = append(dash.Pages, page)
	}
	for _, v := range e.Variables {
		mv := model.Variable{
			Name: v.Name, Title: v.Title, Type: v.Type,
			MultiSelect: v.IsMultiSelection, ReplacementStrategy: v.ReplacementStrategy,
		}
		if v.NRQLQuery != nil {
			mv.NRQL = v.NRQLQuery.Query
		}
		for _, it := range v.Items {
			mv.Options = append(mv.Options, it.Value)
		}
		for _, dv := range v.DefaultValues {
			mv.Default = append(mv.Default, dv.Value.String)
		}
		dash.Variables = append(dash.Variables, mv)
	}
	return dash, nil
}

// ---- alert policies and conditions -----------------------------------------

type policiesData struct {
	Actor struct {
		Account struct {
			Alerts struct {
				PoliciesSearch struct {
					NextCursor *string `json:"nextCursor"`
					Policies   []struct {
						ID                 idString `json:"id"`
						Name               string   `json:"name"`
						IncidentPreference string   `json:"incidentPreference"`
					} `json:"policies"`
				} `json:"policiesSearch"`
			} `json:"alerts"`
		} `json:"account"`
	} `json:"actor"`
}

func (d *discoverer) policies(inv *model.Inventory) error {
	return d.paged("policies", qPolicies, d.acctVars(), func(r *Response) (string, error) {
		var data policiesData
		if err := r.Decode(&data); err != nil {
			return "", err
		}
		ps := data.Actor.Account.Alerts.PoliciesSearch
		for _, p := range ps.Policies {
			inv.Policies = append(inv.Policies, model.AlertPolicy{ID: string(p.ID), Name: p.Name, IncidentPreference: p.IncidentPreference})
		}
		return deref(ps.NextCursor), nil
	})
}

type conditionsData struct {
	Actor struct {
		Account struct {
			Alerts struct {
				NRQLConditionsSearch struct {
					NextCursor     *string `json:"nextCursor"`
					NRQLConditions []struct {
						ID          idString `json:"id"`
						PolicyID    idString `json:"policyId"`
						Name        string   `json:"name"`
						Description string   `json:"description"`
						Enabled     bool     `json:"enabled"`
						Type        string   `json:"type"`
						NRQL        struct {
							Query string `json:"query"`
						} `json:"nrql"`
						Terms []struct {
							Priority             string  `json:"priority"`
							Operator             string  `json:"operator"`
							Threshold            float64 `json:"threshold"`
							ThresholdDuration    int     `json:"thresholdDuration"`
							ThresholdOccurrences string  `json:"thresholdOccurrences"`
						} `json:"terms"`
						Signal *struct {
							AggregationWindow int      `json:"aggregationWindow"`
							AggregationMethod string   `json:"aggregationMethod"`
							AggregationDelay  int      `json:"aggregationDelay"`
							AggregationTimer  int      `json:"aggregationTimer"`
							SlideBy           int      `json:"slideBy"`
							FillOption        string   `json:"fillOption"`
							FillValue         *float64 `json:"fillValue"`
						} `json:"signal"`
						RunbookURL                string `json:"runbookUrl"`
						ViolationTimeLimitSeconds int    `json:"violationTimeLimitSeconds"`
						Expiration                *struct {
							ExpirationDuration          int  `json:"expirationDuration"`
							OpenViolationOnExpiration   bool `json:"openViolationOnExpiration"`
							CloseViolationsOnExpiration bool `json:"closeViolationsOnExpiration"`
						} `json:"expiration"`
						BaselineDirection string `json:"baselineDirection"`
					} `json:"nrqlConditions"`
				} `json:"nrqlConditionsSearch"`
			} `json:"alerts"`
		} `json:"account"`
	} `json:"actor"`
}

func (d *discoverer) conditions(inv *model.Inventory) error {
	return d.paged("conditions", qConditions, d.acctVars(), func(r *Response) (string, error) {
		var data conditionsData
		if err := r.Decode(&data); err != nil {
			return "", err
		}
		cs := data.Actor.Account.Alerts.NRQLConditionsSearch
		for _, c := range cs.NRQLConditions {
			rule := model.AlertRule{
				ID: string(c.ID), PolicyID: string(c.PolicyID), Name: c.Name, Description: c.Description,
				Enabled: c.Enabled, Type: c.Type, NRQL: c.NRQL.Query,
				Terms:             []model.Threshold{},
				BaselineDirection: c.BaselineDirection,
			}
			for _, t := range c.Terms {
				rule.Terms = append(rule.Terms, model.Threshold{
					Priority: t.Priority, Operator: t.Operator, Value: t.Threshold,
					ThresholdDuration: t.ThresholdDuration, ThresholdOccurrences: t.ThresholdOccurrences,
				})
			}
			if s := c.Signal; s != nil {
				rule.AggregationWindow = s.AggregationWindow
				rule.AggregationMethod = s.AggregationMethod
				rule.AggregationDelay = s.AggregationDelay
				rule.AggregationTimer = s.AggregationTimer
				rule.SlideBy = s.SlideBy
				rule.FillOption, rule.FillValue = s.FillOption, s.FillValue
			}
			rule.RunbookURL, rule.ViolationTimeLimitSeconds = c.RunbookURL, c.ViolationTimeLimitSeconds
			if x := c.Expiration; x != nil {
				rule.ExpirationDuration = x.ExpirationDuration
				rule.OpenViolationOnExpiration = x.OpenViolationOnExpiration
				rule.CloseViolationsOnExpiration = x.CloseViolationsOnExpiration
			}
			inv.Rules = append(inv.Rules, rule)
		}
		return deref(cs.NextCursor), nil
	})
}

// ---- workflows, destinations, channels -------------------------------------

type propJSON struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type workflowsData struct {
	Actor struct {
		Account struct {
			AIWorkflows struct {
				Workflows struct {
					NextCursor *string `json:"nextCursor"`
					Entities   []struct {
						ID                        idString `json:"id"`
						Name                      string   `json:"name"`
						Enabled                   bool     `json:"enabled"`
						DestinationConfigurations []struct {
							ChannelID idString `json:"channelId"`
						} `json:"destinationConfigurations"`
						IssuesFilter *struct {
							Predicates []struct {
								Attribute string   `json:"attribute"`
								Operator  string   `json:"operator"`
								Values    []string `json:"values"`
							} `json:"predicates"`
						} `json:"issuesFilter"`
					} `json:"entities"`
				} `json:"workflows"`
			} `json:"aiWorkflows"`
		} `json:"account"`
	} `json:"actor"`
}

type destinationsData struct {
	Actor struct {
		Account struct {
			AINotifications struct {
				Destinations struct {
					NextCursor *string `json:"nextCursor"`
					Entities   []struct {
						ID         idString   `json:"id"`
						Name       string     `json:"name"`
						Type       string     `json:"type"`
						Active     bool       `json:"active"`
						Properties []propJSON `json:"properties"`
					} `json:"entities"`
				} `json:"destinations"`
			} `json:"aiNotifications"`
		} `json:"account"`
	} `json:"actor"`
}

type channelsData struct {
	Actor struct {
		Account struct {
			AINotifications struct {
				Channels struct {
					NextCursor *string `json:"nextCursor"`
					Entities   []struct {
						ID            idString   `json:"id"`
						Name          string     `json:"name"`
						Type          string     `json:"type"`
						DestinationID idString   `json:"destinationId"`
						Properties    []propJSON `json:"properties"`
					} `json:"entities"`
				} `json:"channels"`
			} `json:"aiNotifications"`
		} `json:"account"`
	} `json:"actor"`
}

type destInfo struct {
	name, kind, address string
	hasChannel          bool
}

func (d *discoverer) notifications(inv *model.Inventory) error {
	// Workflows.
	err := d.paged("workflows", qWorkflows, d.acctVars(), func(r *Response) (string, error) {
		var data workflowsData
		if err := r.Decode(&data); err != nil {
			return "", err
		}
		ws := data.Actor.Account.AIWorkflows.Workflows
		for _, w := range ws.Entities {
			wf := model.Workflow{ID: string(w.ID), Name: w.Name, Enabled: w.Enabled}
			if w.IssuesFilter != nil {
				for _, p := range w.IssuesFilter.Predicates {
					op := strings.ToUpper(p.Operator)
					if p.Attribute == "labels.policyIds" && (op == "" || op == "EXACTLY_MATCHES" || op == "EQUAL" || op == "IS") {
						wf.PolicyIDs = append(wf.PolicyIDs, p.Values...)
						continue
					}
					wf.Filters = append(wf.Filters, model.WorkflowFilter{Attribute: p.Attribute, Operator: p.Operator, Values: p.Values})
				}
			}
			for _, dc := range w.DestinationConfigurations {
				if dc.ChannelID != "" {
					wf.TargetIDs = append(wf.TargetIDs, string(dc.ChannelID))
				}
			}
			inv.Workflows = append(inv.Workflows, wf)
		}
		return deref(ws.NextCursor), nil
	})
	if err != nil {
		return err
	}

	// Destinations (address lives here).
	dests := map[string]*destInfo{}
	var destOrder []string
	err = d.paged("destinations", qDestinations, d.acctVars(), func(r *Response) (string, error) {
		var data destinationsData
		if err := r.Decode(&data); err != nil {
			return "", err
		}
		ds := data.Actor.Account.AINotifications.Destinations
		for _, x := range ds.Entities {
			id := string(x.ID)
			dests[id] = &destInfo{name: x.Name, kind: targetKind(x.Type), address: addressOf(x.Properties)}
			destOrder = append(destOrder, id)
		}
		return deref(ds.NextCursor), nil
	})
	if err != nil {
		return err
	}

	// Channels: one NotifyTarget per channel, resolved with its destination.
	err = d.paged("channels", qChannels, d.acctVars(), func(r *Response) (string, error) {
		var data channelsData
		if err := r.Decode(&data); err != nil {
			return "", err
		}
		cs := data.Actor.Account.AINotifications.Channels
		for _, ch := range cs.Entities {
			t := model.NotifyTarget{ID: string(ch.ID), Name: ch.Name, Kind: targetKind(ch.Type), Address: addressOf(ch.Properties)}
			if di := dests[string(ch.DestinationID)]; di != nil {
				di.hasChannel = true
				if t.Kind == "OTHER" {
					t.Kind = di.kind
				}
				if di.address != "" {
					t.Address = di.address
				}
				if t.Name == "" {
					t.Name = di.name
				}
			}
			inv.Destinations = append(inv.Destinations, t)
		}
		return deref(cs.NextCursor), nil
	})
	if err != nil {
		return err
	}
	// Destinations with no channel are still reported (ID = destination id).
	for _, id := range destOrder {
		if di := dests[id]; !di.hasChannel {
			inv.Destinations = append(inv.Destinations, model.NotifyTarget{ID: id, Name: di.name, Kind: di.kind, Address: di.address})
		}
	}
	return nil
}

// targetKind maps NR channel/destination types onto model kinds.
func targetKind(t string) string {
	u := strings.ToUpper(t)
	switch {
	case u == "EMAIL":
		return "EMAIL"
	case u == "WEBHOOK":
		return "WEBHOOK"
	case strings.HasPrefix(u, "SLACK"):
		return "SLACK"
	case strings.HasPrefix(u, "PAGERDUTY"):
		return "PAGERDUTY"
	}
	return "OTHER"
}

// addressOf picks the human address from key/value properties: the email
// recipients or the webhook URL (UNSURE: property keys "email" and "url").
func addressOf(props []propJSON) string {
	// VERIFIED live: EMAIL destinations return `email` empty and carry the
	// recipient in `link_sent_email`.
	for _, want := range []string{"email", "link_sent_email", "url"} {
		for _, p := range props {
			if strings.EqualFold(p.Key, want) && p.Value != "" {
				return p.Value
			}
		}
	}
	return ""
}

// ---- helpers ----------------------------------------------------------------

func (d *discoverer) sortInventory(inv *model.Inventory) {
	sort.SliceStable(inv.Entities, func(i, j int) bool {
		a, b := inv.Entities[i], inv.Entities[j]
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.GUID < b.GUID
	})
	sort.SliceStable(inv.Dashboards, func(i, j int) bool { return inv.Dashboards[i].Name < inv.Dashboards[j].Name })
	sort.SliceStable(inv.Policies, func(i, j int) bool { return inv.Policies[i].Name < inv.Policies[j].Name })
	sort.SliceStable(inv.Rules, func(i, j int) bool {
		if inv.Rules[i].PolicyID != inv.Rules[j].PolicyID {
			return inv.Rules[i].PolicyID < inv.Rules[j].PolicyID
		}
		return inv.Rules[i].Name < inv.Rules[j].Name
	})
	sort.SliceStable(inv.Workflows, func(i, j int) bool { return inv.Workflows[i].Name < inv.Workflows[j].Name })
	sort.SliceStable(inv.Destinations, func(i, j int) bool { return inv.Destinations[i].Name < inv.Destinations[j].Name })
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// idString decodes a GraphQL ID that may arrive as a JSON string or number.
type idString string

func (i *idString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		*i = ""
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		v, err := strconv.Unquote(s)
		if err != nil {
			return err
		}
		*i = idString(v)
		return nil
	}
	*i = idString(s)
	return nil
}
