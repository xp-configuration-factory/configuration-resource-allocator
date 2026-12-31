package main

import (
	"fmt"
	"strings"
	"unicode"

	"k8s.io/utils/ptr"

	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"
)

// statusOf is what the function adds to the source's status, by field path.
// status.discovered is there already, from the step before.
func statusOf(in *input) map[string]any {
	return map[string]any{
		"status.inventoryCount": len(in.inventory.items),
		"status.drifted":        in.inventory.drifted,
		"status.poolRef":        in.name,
	}
}

// drifted is the condition that says whether an item is granted that the query
// no longer returns.
func drifted(in *input) *fnv1.Condition {
	inv := in.inventory
	c := &fnv1.Condition{Type: "Drifted", Target: fnv1.Target_TARGET_COMPOSITE.Enum()}
	if len(inv.drifted) > 0 {
		c.Status = fnv1.Status_STATUS_CONDITION_TRUE
		c.Reason = "OrphanedGrants"
		c.Message = ptr.To(fmt.Sprintf("%d granted item(s) no longer returned by the query, retained in inventory: %s",
			len(inv.drifted), quotedList(inv.drifted)))
	} else {
		c.Status = fnv1.Status_STATUS_CONDITION_FALSE
		c.Reason = "InSync"
		c.Message = ptr.To(fmt.Sprintf("%d item(s) discovered; inventory matches the query", len(inv.items)))
	}
	return c
}

// summary is the run's message for the user.
func summary(in *input) string {
	return fmt.Sprintf("discovered %d item(s), %d drifted", len(in.inventory.items), len(in.inventory.drifted))
}

// quotedList writes items as Python writes a list of strings: ['a', 'b']. The
// condition's message has had this form from the start.
func quotedList(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = quote(item)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// quote puts an item in single quotes, or in double quotes if it has single ones
// only, and escapes what can't be printed.
func quote(item string) string {
	q := '\''
	if strings.Contains(item, "'") && !strings.Contains(item, `"`) {
		q = '"'
	}
	var b strings.Builder
	b.WriteRune(q)
	for _, r := range item {
		switch {
		case r == q || r == '\\':
			b.WriteRune('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case unicode.IsPrint(r):
			b.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	b.WriteRune(q)
	return b.String()
}
