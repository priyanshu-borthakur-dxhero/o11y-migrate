package newrelic

import (
	"context"
	"encoding/json"
	"fmt"
)

// qNRQL runs one NRQL query. It is a plain query, so the read-only guard allows
// it. VERIFIED live 2026-12-10: actor.account(id).nrql(query, timeout) { results }.
const qNRQL = `query RunNRQL($accountId: Int!, $nrql: Nrql!) {
  actor {
    account(id: $accountId) {
      nrql(query: $nrql, timeout: 60) { results }
    }
  }
}`

// NRQL runs a read-only NRQL query against one account and returns the result
// rows exactly as the API gave them.
func (c *Client) NRQL(ctx context.Context, accountID int64, nrql string) ([]map[string]any, error) {
	resp, err := c.Query(ctx, qNRQL, map[string]any{"accountId": accountID, "nrql": nrql})
	if err != nil {
		return nil, err
	}
	var data struct {
		Actor struct {
			Account struct {
				NRQL struct {
					Results []map[string]any `json:"results"`
				} `json:"nrql"`
			} `json:"account"`
		} `json:"actor"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return nil, fmt.Errorf("newrelic: nrql response: %w", err)
	}
	return data.Actor.Account.NRQL.Results, nil
}
