package ports

// LabelCount is a native aggregate row: a label (a day as `YYYY-MM-DD` or a status name) and its count. Several
// providers return it to admin (push, links, reviews summaries), so it lives here instead of in one provider's file
// (Kotlin admin/persistence/AdminRows.kt LabelCount).
type LabelCount struct {
	Label string
	Total int64
}
