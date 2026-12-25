package account

import "fmt"

// BatchKey names one command of Batch::strict. The answers come in the order
// of these names, so the numbers have the same length: 10 must not sort before 2.
func BatchKey(i int) string { return fmt.Sprintf("command-%03d", i) }
