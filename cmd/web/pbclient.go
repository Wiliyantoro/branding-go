package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"
)

type pbClient struct {
	baseURL    string
	email      string
	password   string
	token      string
	tokenMu    sync.RWMutex
	tokenExp   time.Time
	httpClient *http.Client
}

func newPBClient() *pbClient {
	return &pbClient{
		baseURL:    "http://127.0.0.1:8190",
		email:      os.Getenv("PB_ADMIN_EMAIL"),
		password:   os.Getenv("PB_ADMIN_PASSWORD"),
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *pbClient) authToken() (string, error) {
	c.tokenMu.RLock()
	if c.token != "" && time.Now().Before(c.tokenExp) {
		defer c.tokenMu.RUnlock()
		return c.token, nil
	}
	c.tokenMu.RUnlock()

	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	// double check after write lock
	if c.token != "" && time.Now().Before(c.tokenExp) {
		return c.token, nil
	}
	body := map[string]string{"identity": c.email, "password": c.password}
	buf, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", c.baseURL+"/api/collections/_superusers/auth-with-password", bytes.NewReader(buf))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("pb auth %d", resp.StatusCode)
	}
	var res struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", err
	}
	c.token = res.Token
	c.tokenExp = time.Now().Add(24 * time.Hour)
	return c.token, nil
}

func (c *pbClient) do(method, path string, query url.Values, body any) ([]byte, error) {
	token, err := c.authToken()
	if err != nil {
		return nil, err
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
		return nil, fmt.Errorf("pb %s %s -> %d: %s", method, path, resp.StatusCode, string(out))
	}
	return out, nil
}

type PBRecord struct {
	ID              string                 `json:"id"`
	Created         string                 `json:"created"`
	Updated         string                 `json:"updated"`
	CollectionID    string                 `json:"collectionId"`
	CollectionName  string                 `json:"collectionName"`
	Data            map[string]interface{} `json:"-"`
	raw             []byte
}

func (p *PBRecord) UnmarshalJSON(data []byte) error {
	p.raw = data
	var raw struct {
		ID              string                 `json:"id"`
		Created         string                 `json:"created"`
		Updated         string                 `json:"updated"`
		CollectionID    string                 `json:"collectionId"`
		CollectionName  string                 `json:"collectionName"`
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
	Page       int         `json:"page"`
	PerPage    int         `json:"perPage"`
	TotalPages int         `json:"totalPages"`
	TotalItems int         `json:"totalItems"`
	Items      []PBRecord  `json:"items"`
}

func (c *pbClient) listRecords(collection string, query url.Values) (*PBList, error) {
	out, err := c.do("GET", "/api/collections/"+collection+"/records", query, nil)
	if err != nil {
		return nil, err
	}
	var list PBList
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, err
	}
	for i := range list.Items {
		list.Items[i].Data = map[string]interface{}{}
		json.Unmarshal(list.Items[i].raw, &list.Items[i].Data)
	}
	return &list, nil
}

func (c *pbClient) getRecord(collection, id string) (*PBRecord, error) {
	out, err := c.do("GET", "/api/collections/"+collection+"/records/"+id, nil, nil)
	if err != nil {
		return nil, err
	}
	var rec PBRecord
	if err := json.Unmarshal(out, &rec); err != nil {
		return nil, err
	}
	rec.Data = map[string]interface{}{}
	json.Unmarshal(rec.raw, &rec.Data)
	return &rec, nil
}

func (c *pbClient) createRecord(collection string, data map[string]interface{}) (*PBRecord, error) {
	out, err := c.do("POST", "/api/collections/"+collection+"/records", nil, data)
	if err != nil {
		return nil, err
	}
	var rec PBRecord
	json.Unmarshal(out, &rec)
	rec.Data = data
	return &rec, nil
}

func (c *pbClient) updateRecord(collection, id string, data map[string]interface{}) (*PBRecord, error) {
	out, err := c.do("PATCH", "/api/collections/"+collection+"/records/"+id, nil, data)
	if err != nil {
		return nil, err
	}
	var rec PBRecord
	json.Unmarshal(out, &rec)
	rec.Data = data
	return &rec, nil
}

func (c *pbClient) deleteRecord(collection, id string) error {
	_, err := c.do("DELETE", "/api/collections/"+collection+"/records/"+id, nil, nil)
	return err
}

var pb = newPBClient()

func pbAdminRequired(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, err := r.Cookie("pb_admin_session")
		if err != nil {
			http.Redirect(w, r, "/admin/login", http.StatusFound)
			return
		}
		next(w, r)
	}
}
