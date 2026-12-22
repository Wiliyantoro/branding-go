package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

type pbClient struct {
	baseURL    string
	httpClient *http.Client
}

func newPBClient() *pbClient {
	return &pbClient{
		baseURL:    "http://127.0.0.1:8190",
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

type pbError struct {
	Status int
	Body   string
}

func (e *pbError) Error() string {
	return fmt.Sprintf("pocketbase request failed with status %d", e.Status)
}

func pbErrorStatus(err error) int {
	if e, ok := err.(*pbError); ok {
		return e.Status
	}
	return 0
}

type pbAuthResult struct {
	Token  string   `json:"token"`
	Record PBRecord `json:"record"`
}

// authWithPassword verifies a PocketBase superuser and returns that user's
// own API token. Admin API calls use this per-session token instead of a
// shared service credential from the environment.
func (c *pbClient) authWithPassword(email, password string) (*pbAuthResult, error) {
	return c.authWithPasswordCollection("_superusers", email, password)
}

func (c *pbClient) authWithPasswordCollection(collection, email, password string) (*pbAuthResult, error) {
	body := map[string]string{"identity": email, "password": password}
	buf, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, c.baseURL+"/api/collections/"+url.PathEscape(collection)+"/auth-with-password", bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, &pbError{Status: resp.StatusCode, Body: string(out)}
	}
	var res pbAuthResult
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, err
	}
	if res.Token == "" || res.Record.ID == "" {
		return nil, fmt.Errorf("pocketbase auth response incomplete")
	}
	return &res, nil
}

func (c *pbClient) do(token, method, path string, query url.Values, body any) ([]byte, error) {
	if token == "" {
		return nil, fmt.Errorf("pocketbase token kosong")
	}
	u := c.baseURL + path
	if query != nil {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		buf, _ := json.Marshal(body)
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, u, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &pbError{Status: resp.StatusCode, Body: string(out)}
	}
	return out, nil
}

type PBRecord struct {
	ID             string                 `json:"id"`
	Created        string                 `json:"created"`
	Updated        string                 `json:"updated"`
	CollectionID   string                 `json:"collectionId"`
	CollectionName string                 `json:"collectionName"`
	Data           map[string]interface{} `json:"-"`
	raw            []byte
}

func (p *PBRecord) UnmarshalJSON(data []byte) error {
	p.raw = data
	var raw struct {
		ID             string `json:"id"`
		Created        string `json:"created"`
		Updated        string `json:"updated"`
		CollectionID   string `json:"collectionId"`
		CollectionName string `json:"collectionName"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	p.ID = raw.ID
	p.Created = raw.Created
	p.Updated = raw.Updated
	p.CollectionID = raw.CollectionID
	p.CollectionName = raw.CollectionName
	p.Data = map[string]interface{}{}
	return json.Unmarshal(data, &p.Data)
}

func (p *PBRecord) field(k string) interface{} {
	if p.Data == nil {
		return nil
	}
	return p.Data[k]
}

func (p *PBRecord) String(k string) string {
	v := p.field(k)
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%v", v)
}

func (p *PBRecord) Bool(k string) bool {
	v := p.field(k)
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func (p *PBRecord) Int(k string) int {
	v := p.field(k)
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

type PBList struct {
	Page       int        `json:"page"`
	PerPage    int        `json:"perPage"`
	TotalPages int        `json:"totalPages"`
	TotalItems int        `json:"totalItems"`
	Items      []PBRecord `json:"items"`
}

func pbRecordsPath(collection string) string {
	return "/api/collections/" + url.PathEscape(collection) + "/records"
}

func (c *pbClient) listRecords(token, collection string, query url.Values) (*PBList, error) {
	out, err := c.do(token, http.MethodGet, pbRecordsPath(collection), query, nil)
	if err != nil {
		return nil, err
	}
	var list PBList
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, err
	}
	return &list, nil
}

func (c *pbClient) getRecord(token, collection, id string) (*PBRecord, error) {
	out, err := c.do(token, http.MethodGet, pbRecordsPath(collection)+"/"+url.PathEscape(id), nil, nil)
	if err != nil {
		return nil, err
	}
	var rec PBRecord
	if err := json.Unmarshal(out, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

func (c *pbClient) createRecord(token, collection string, data map[string]interface{}) (*PBRecord, error) {
	out, err := c.do(token, http.MethodPost, pbRecordsPath(collection), nil, data)
	if err != nil {
		return nil, err
	}
	var rec PBRecord
	if err := json.Unmarshal(out, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

func (c *pbClient) updateRecord(token, collection, id string, data map[string]interface{}) (*PBRecord, error) {
	out, err := c.do(token, http.MethodPatch, pbRecordsPath(collection)+"/"+url.PathEscape(id), nil, data)
	if err != nil {
		return nil, err
	}
	var rec PBRecord
	if err := json.Unmarshal(out, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

func (c *pbClient) deleteRecord(token, collection, id string) error {
	_, err := c.do(token, http.MethodDelete, pbRecordsPath(collection)+"/"+url.PathEscape(id), nil, nil)
	return err
}

var pb = newPBClient()
