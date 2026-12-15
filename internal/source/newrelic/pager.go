package newrelic

import (
	"context"
	"fmt"
)

// maxPages bounds a runaway pager (a server that keeps returning cursors).
const maxPages = 10000

// Paginate runs query repeatedly. NerdGraph carries the cursor inside the
// request body (variables[cursorVar]), so each request is built from the
// previous response: handle receives the page and returns the next cursor, or
// "" when there are no more pages. handle is called for every page, including
// pages that came back with GraphQL errors (resp is non-nil, err is the
// *GraphQLError) so the caller can snapshot the raw body before deciding;
// returning a non-nil error from handle stops paging.
func (c *Client) Paginate(
	ctx context.Context,
	query string,
	vars map[string]any,
	cursorVar string,
	handle func(page int, resp *Response, qerr error) (next string, err error),
) error {
	cur := cloneVars(vars)
	delete(cur, cursorVar)
	seen := map[string]bool{}
	for page := 1; ; page++ {
		if page > maxPages {
			return fmt.Errorf("newrelic: pager exceeded %d pages", maxPages)
		}
		resp, qerr := c.Query(ctx, query, cur)
		if resp == nil && qerr != nil {
			return qerr
		}
		next, err := handle(page, resp, qerr)
		if err != nil {
			return err
		}
		if next == "" {
			return nil
		}
		if seen[next] {
			return fmt.Errorf("newrelic: pager cursor %q repeated; stopping", next)
		}
		seen[next] = true
		cur = cloneVars(vars)
		cur[cursorVar] = next
	}
}

func cloneVars(v map[string]any) map[string]any {
	out := make(map[string]any, len(v)+1)
	for k, x := range v {
		out[k] = x
	}
	return out
}
