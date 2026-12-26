package account

import (
	"context"
	"encoding/json"
	"fmt"
)

// Question is one call of a batch.
type Question struct {
	Module, Function string
	Arguments        map[string]string
}

func (q Question) MarshalJSON() ([]byte, error) {
	if len(q.Arguments) == 0 {
		return json.Marshal([]any{q.Module, q.Function})
	}
	return json.Marshal([]any{q.Module, q.Function, q.Arguments})
}

// Several gives one parameter many values. cPanel takes them under numbered
// names. It sorts these, and 10 must not come before 2.
func Several(params map[string]string, name string, values []string) {
	for i, value := range values {
		params[fmt.Sprintf("%s-%04d", name, i)] = value
	}
}

// Batch asks cPanel several questions at once. The answers have the same order.
//
// WHM refuses every batch that needs a module of cPanel's own binary, such as
// Email. The uapi command accepts it, but it runs with the rights of the
// account. Never decide with its answers what the account may do.
func (a Account) Batch(ctx context.Context, questions []Question, out any) error {
	commands := make([]string, len(questions))
	for i, q := range questions {
		command, err := json.Marshal(q)
		if err != nil {
			return err
		}
		commands[i] = string(command)
	}
	input := map[string]string{}
	Several(input, "command", commands)
	var reply struct{ Result answer }
	if err := a.ask(ctx, input, &reply, "uapi", "--output=json", "--input=json", "--user="+a.Name, "Batch", "strict"); err != nil {
		return fmt.Errorf("cPanel batch %w", err)
	}
	if err := reply.Result.read(out); err != nil {
		return fmt.Errorf("cPanel batch %w", err)
	}
	return nil
}
