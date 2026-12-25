package refuse

// Refusal is an error that the reader can do something about. It carries its
// own HTTP status, and the page shows its text. Every other error is a fault:
// the details go to the service log and the page only says that there is one.
type Refusal struct {
	Status int
	Text   string
}

func New(status int, text string) error { return &Refusal{status, text} }

func (r *Refusal) Error() string { return r.Text }
