package grafanaapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
)

var NotFound = errors.New("not found")

type Client struct {
	HTTP     *http.Client
	Password string
	Org      int
}

func (g Client) Request(method, path string, body, result any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, "http://127.0.0.1:3000/api"+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.SetBasicAuth("qlab-local-root", g.Password)
	req.Header.Set("Content-Type", "application/json")
	if g.Org > 0 {
		req.Header.Set("X-Grafana-Org-Id", strconv.Itoa(g.Org))
	}
	res, err := g.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return NotFound
	}
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("Grafana %s %s: %s", method, path, res.Status)
	}
	if result != nil {
		return json.NewDecoder(res.Body).Decode(result)
	}
	return nil
}
