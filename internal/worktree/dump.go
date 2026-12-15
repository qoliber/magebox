package worktree

import (
	"bytes"
	"fmt"
	"path"
	"sort"
	"strings"
)

// TailBuffer keeps the last Max bytes written to it.
type TailBuffer struct {
	Max int
	buf []byte
}

func (t *TailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.Max {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.Max:]...)
	}
	return len(p), nil
}

// Bytes returns the buffered tail.
func (t *TailBuffer) Bytes() []byte { return t.buf }

// DumpCompleted reports whether a mysqldump stream ended normally: mysqldump
// writes "-- Dump completed" as its last line.
func DumpCompleted(tail []byte) bool {
	return bytes.Contains(tail, []byte("-- Dump completed"))
}

// StripGroups are named sets of table patterns whose data a worktree database
// copy can leave out, keeping only their structure. The patterns match table
// names, with * as wildcard.
var StripGroups = map[string][]string{
	"log": {
		"report_event", "report_viewed_product_*", "report_compared_product_*",
		"customer_visitor", "customer_log", "cron_schedule", "magento_logging_event*",
		"adminnotification_inbox",
	},
	"sessions": {"session", "persistent_session", "oauth_nonce", "admin_user_session"},
	"queue":    {"queue_message", "queue_message_status", "magento_bulk", "magento_operation"},
	"search":   {"search_query", "catalogsearch_recommendations"},
	"quotes":   {"quote", "quote_*"},
	"sales": {
		"sales_order", "sales_order_address", "sales_order_grid", "sales_order_item",
		"sales_order_payment", "sales_order_status_history", "sales_order_tax", "sales_order_tax_item",
		"sales_invoice", "sales_invoice_*", "sales_shipment", "sales_shipment_*",
		"sales_creditmemo", "sales_creditmemo_*", "sales_payment_transaction",
		"sales_*_aggregated*", "sales_bestsellers_aggregated_*",
	},
}

// developmentGroups is what the "development" group expands to.
var developmentGroups = []string{"log", "sessions", "queue", "search", "quotes", "sales"}

// StripPatterns expands a comma-separated strip specification into table
// patterns. Elements starting with @ name a group ("@sales", "@development");
// other elements are table patterns themselves ("mailchimp_*").
func StripPatterns(spec string) ([]string, error) {
	var patterns []string
	for _, item := range strings.Split(spec, ",") {
		item = strings.TrimSpace(item)
		switch {
		case item == "":
			continue
		case item == "@development":
			for _, g := range developmentGroups {
				patterns = append(patterns, StripGroups[g]...)
			}
		case strings.HasPrefix(item, "@"):
			group, ok := StripGroups[strings.TrimPrefix(item, "@")]
			if !ok {
				return nil, fmt.Errorf("unknown strip group %q, known groups: %s", item, strings.Join(StripGroupNames(), ", "))
			}
			patterns = append(patterns, group...)
		default:
			if _, err := path.Match(item, ""); err != nil {
				return nil, fmt.Errorf("invalid table pattern %q", item)
			}
			patterns = append(patterns, item)
		}
	}
	return patterns, nil
}

// StripGroupNames returns the known group names, prefixed with @.
func StripGroupNames() []string {
	names := []string{"@development"}
	for g := range StripGroups {
		names = append(names, "@"+g)
	}
	sort.Strings(names[1:])
	return names
}

// MatchTables returns the tables matching any of the patterns.
func MatchTables(tables, patterns []string) []string {
	var matched []string
	for _, t := range tables {
		for _, p := range patterns {
			if ok, _ := path.Match(p, t); ok {
				matched = append(matched, t)
				break
			}
		}
	}
	return matched
}
