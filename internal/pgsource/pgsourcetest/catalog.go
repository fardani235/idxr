// Package pgsourcetest is a catalog that needs no PostgreSQL server, for the
// tests of the db source and of the db command.
package pgsourcetest

import (
	"context"
	"sync"

	"idxr/internal/pgsource"
)

// Catalog is a pgsource.Catalog that answers from memory. The zero value is
// an empty database that accepts every connection.
type Catalog struct {
	mu sync.Mutex
	// Snapshot is what a read finds. A read returns a copy, so a test may
	// change it between two runs.
	Snapshot pgsource.Snapshot
	// VerifyErr and ReadErr, when set, are what Verify and Read return.
	VerifyErr, ReadErr error
	// Rows are the rows of a table, keyed by schema.name, that a read with
	// samples copies from; a table without an entry holds no rows.
	Rows map[string][][]string
	// Unreadable are the tables the role cannot read, keyed by schema.name,
	// with the reason the server gives.
	Unreadable map[string]string
	// OnRead, when set, is called at the start of every read, and OnVerify
	// at the start of every check of the connection.
	OnRead   func(ctx context.Context)
	OnVerify func(ctx context.Context)

	// Verified and Reads count the calls, and Samples holds what each read
	// was asked for.
	Verified, Reads int
	Samples         []int
}

// Verify counts the call and returns VerifyErr.
func (c *Catalog) Verify(ctx context.Context) error {
	c.mu.Lock()
	onVerify := c.OnVerify
	c.mu.Unlock()
	if onVerify != nil {
		onVerify(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Verified++
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.VerifyErr
}

// Read returns a copy of Snapshot. With samples, every ordinary and
// partitioned table gets up to that many of its Rows, ordered as the real
// catalog orders them: by the primary key when the table has one, by ctid
// for an ordinary table, and in table order otherwise. A table in
// Unreadable gets its reason instead, and views get nothing.
func (c *Catalog) Read(ctx context.Context, samples int) (*pgsource.Snapshot, error) {
	c.mu.Lock()
	onRead := c.OnRead
	c.Reads++
	c.Samples = append(c.Samples, samples)
	c.mu.Unlock()
	if onRead != nil {
		onRead(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.ReadErr != nil {
		return nil, c.ReadErr
	}
	out := &pgsource.Snapshot{
		Functions:  append([]pgsource.Function(nil), c.Snapshot.Functions...),
		Extensions: append([]pgsource.Extension(nil), c.Snapshot.Extensions...),
	}
	for _, t := range c.Snapshot.Types {
		t.Labels = append([]string(nil), t.Labels...)
		t.Constraints = append([]pgsource.Constraint(nil), t.Constraints...)
		t.Attributes = append([]pgsource.Column(nil), t.Attributes...)
		out.Types = append(out.Types, t)
	}
	for _, r := range c.Snapshot.Relations {
		r.Columns = append([]pgsource.Column(nil), r.Columns...)
		r.Constraints = append([]pgsource.Constraint(nil), r.Constraints...)
		r.Indexes = append([]pgsource.Index(nil), r.Indexes...)
		r.Triggers = append([]pgsource.Trigger(nil), r.Triggers...)
		r.Sample, r.SampleError = nil, ""
		if samples > 0 && (r.Kind == pgsource.RelTable || r.Kind == pgsource.RelPartitioned) {
			key := r.Schema + "." + r.Name
			if reason, refused := c.Unreadable[key]; refused {
				r.SampleError = reason
			} else {
				s := &pgsource.Sample{Order: pgsource.OrderTable}
				for _, con := range r.Constraints {
					if con.Kind == "p" {
						s.Order = pgsource.OrderPrimaryKey
					}
				}
				if s.Order == pgsource.OrderTable && r.Kind == pgsource.RelTable {
					s.Order = pgsource.OrderCtid
				}
				for _, col := range r.Columns {
					s.Columns = append(s.Columns, col.Name)
				}
				rows := c.Rows[key]
				if len(rows) > samples {
					rows = rows[:samples]
				}
				for _, row := range rows {
					s.Rows = append(s.Rows, append([]string(nil), row...))
				}
				r.Sample = s
			}
		}
		out.Relations = append(out.Relations, r)
	}
	return out, nil
}
