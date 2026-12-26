package groups

import "slices"

// Renamed is the book after cPanel gave an account another name. Jobs and saved
// filters that name it go on with it. It returns false when nothing names it.
func (b Book) Renamed(id, from, to string) (Book, bool) {
	changed := false
	filter := func(f GroupFilter) GroupFilter {
		f.Rows = slices.Clone(f.Rows)
		for i, row := range f.Rows {
			f.Rows[i] = slices.Clone(row)
			for j, r := range row {
				if (r.Field != "account" && r.Field != "owner") || !slices.Contains(r.Values, from) {
					continue
				}
				names := slices.DeleteFunc(slices.Clone(r.Values), func(v string) bool { return v == from || v == to })
				f.Rows[i][j].Values = append(names, to)
				changed = true
			}
		}
		return f
	}
	b.Filters, b.Jobs = slices.Clone(b.Filters), slices.Clone(b.Jobs)
	for i := range b.Filters {
		b.Filters[i].Filter = filter(b.Filters[i].Filter)
	}
	for i := range b.Jobs {
		g := &b.Jobs[i]
		g.Filter = filter(g.Filter)
		if g.Report == nil {
			continue
		}
		report := *g.Report
		report.Members = slices.Clone(report.Members)
		for j := range report.Members {
			if m := &report.Members[j]; m.Account == from && m.Binding == id {
				m.Account, changed = to, true
			}
		}
		g.Report = &report
	}
	return b, changed
}
