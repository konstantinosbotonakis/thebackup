package main

// refusal is an error that the reader can do something about. It carries its
// own HTTP status, and the page shows its text. Every other error is a fault:
// the details go to the service log and the page only says that there is one.
type refusal struct {
	status int
	text   string
}

func refuse(status int, text string) error { return &refusal{status, text} }

func (r *refusal) Error() string { return r.text }
