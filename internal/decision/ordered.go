package decision

import (
	"bytes"
	"encoding/json"

	"github.com/baalimago/clai/internal/diag"
)

// Member is one key and value of an OrderedObject.
type Member struct {
	Key   string
	Value any
}

// OrderedObject is a JSON object written in its members' order: replies and
// requests keep the questions document's order, which a Go map cannot.
type OrderedObject []Member

func (o OrderedObject) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(m.Key)
		if err != nil {
			return nil, diag.Errorf("decision: encode key %q: %w", m.Key, err)
		}
		value, err := json.Marshal(m.Value)
		if err != nil {
			return nil, diag.Errorf("decision: encode %q: %w", m.Key, err)
		}
		buf.Write(key)
		buf.WriteByte(':')
		buf.Write(value)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}
