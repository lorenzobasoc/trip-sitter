package model

import "encoding/json"

type Request struct {
	ID      string            `json:"id"` // "r001", "r002"… in ordine stabile
	Method  string            `json:"method"`
	Path    string            `json:"path"` // con la query string
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body,omitempty"`
	Source  string            `json:"source"` // "schemathesis" | "extra"
}

type Call struct {
	Method string `json:"method"`
	URL    string `json:"url"`
	Status int    `json:"status"` // 0 = la chiamata è fallita senza risposta (connessione rifiutata, timeout, DNS)
}

type Response struct {
	RequestID string           `json:"request_id"`
	Status    int              `json:"status"`
	Body      []byte           `json:"body"`
	Queries   []string         `json:"queries"` // testo SQL senza parametri
	Calls     []Call           `json:"calls"`
	Lines     map[string][]int `json:"lines,omitempty"`
}

type Change struct {
	Key        string   `json:"key"` // sha1(endpoint|kind|path normalizzato|head)
	RequestID  string   `json:"request_id"`
	Endpoint   string   `json:"endpoint"` // "POST /checkout" (template OpenAPI)
	Kind       string   `json:"kind"`     // removed|added|changed|status|queries|calls|reordered|new-endpoint|removed-endpoint
	Path       string   `json:"path"`     // JSON pointer; "" per status/queries/calls
	Base       string   `json:"base"`     // valore JSON-encoded
	Head       string   `json:"head"`
	Relevance  string   `json:"relevance"` // high|medium|low
	New        bool     `json:"new"`       // non presente nel giro precedente
	Approved   bool     `json:"approved"`
	Intents    []string `json:"intents,omitempty"`    // ID degli intenti in ordine di dichiarazione, le cui righe la richiesta ha eseguito
	Undeclared bool     `json:"undeclared,omitempty"` // la richiesta ha eseguito righe non dichiarate
}

// Approval è una change approvata; Path è normalizzato con diff.NormalizePath.
type Approval struct {
	Key      string `json:"key"`
	Endpoint string `json:"endpoint"`
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Round    int    `json:"round"`
}
