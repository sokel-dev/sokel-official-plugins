// kbstore-es: a knowledge-base storage engine plugin (Elasticsearch 8).
// v4 contract (aicraft-hub docs/knowledge-base-rag.md §0.5): storage and retrieval only — chunking
// /embedding/fusion/rerank all live on the platform.
// 8 Internal operations: kb_create/kb_drop/chunks_upsert/doc_delete/vector_query/keyword_query/
// chunks_browse/mget.
// The mapping/query construction is ported from rag-prototype v2 (one index + alias per knowledge
// base, flattened fields, the ik fallback chain, distance_feature recency).
package main

//go:generate go run github.com/sokel-dev/sokel-plugin-sdk/cmd/sokel-gen
// The contract is provided by zz_sokel.go (AST-generated, not runtime reflection). Regenerate after
// changing an input/output struct or its tags.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/sokel-dev/sokel-official-plugins/kbstore-es/schema"
	"github.com/sokel-dev/sokel-plugin-sdk/sokel"
)

func main() {
	token := sokel.Env("TOKEN")
	if token == "" {
		log.Fatal("请设置 SOKEL_TOKEN")
	}
	p := sokel.New(sokel.Config{
		Endpoint: sokel.EnvOr("ENDPOINT", "http://localhost:8088"),
		Token:    token,
		Name:     "kbstore-es",
	})
	RegisterCredential(p) // credential contract (generated from the schema declaration; Cred lives in zz_credential.go)
	// Self-reported capabilities: ES supports all four here (BM25 with ik tokenization,
	// distance_feature recency, range time filtering, multi_match field boosting). Reporting this
	// honestly is what makes comparing storage engines possible.
	p.SetCapabilities(map[string]bool{
		sokel.CapKeywordBM25: true, sokel.CapRecency: true, sokel.CapTimeRange: true, sokel.CapFieldBoosts: true,
		sokel.CapArrayFilters: true, // term queries match any element of an array field
		sokel.CapRangeFilters: true, // gte / lte become a range clause, compared by the field mapping
	})
	p.SetDoc(usageDoc, "") // usage doc (docs/*.md): reported to the platform with the handshake
	reg := func(id, label string, h any) {}
	_ = reg
	OnHealthCheck(p, opHealthCheck)
	OnKbCreate(p, opKBCreate)
	OnKbDrop(p, opKBDrop)
	OnChunksUpsert(p, opUpsert)
	OnDocDelete(p, opDocDelete)
	OnVectorQuery(p, opVectorQuery)
	OnKeywordQuery(p, opKeywordQuery)
	OnChunksBrowse(p, opBrowse)
	OnMget(p, opMget)
	if err := p.Run(); err != nil {
		log.Fatal(err)
	}
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// —— ES REST client ——

type es struct {
	base string
	key  string
	ns   string
	hc   *http.Client
}

func esOf(ctx sokel.Ctx) (*es, error) {
	c := ctx.Credential()
	if c == nil || c["es_url"] == "" {
		return nil, fmt.Errorf("缺少 ES 凭证(es_url)")
	}
	ns := c["namespace"]
	if ns == "" {
		ns = "sokel"
	}
	return &es{base: strings.TrimRight(c["es_url"], "/"), key: c["api_key"], ns: ns, hc: &http.Client{Timeout: 60 * time.Second}}, nil
}

func (e *es) do(ctx context.Context, method, path string, body any) (map[string]any, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode Elasticsearch request: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	return e.request(ctx, method, path, "application/json", rd)
}

type esHTTPError struct {
	status int
	kind   string
	detail string
}

func (e *esHTTPError) Error() string { return e.detail }

func hasESStatus(err error, status int, kind string) bool {
	var response *esHTTPError
	return errors.As(err, &response) && response.status == status && (kind == "" || response.kind == kind)
}

func (e *es) request(ctx context.Context, method, path, contentType string, body io.Reader) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, method, e.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	if e.key != "" {
		req.Header.Set("Authorization", "ApiKey "+e.key)
	}
	resp, err := e.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("contact Elasticsearch: %w", err)
	}
	defer resp.Body.Close()
	const maxResponse = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, fmt.Errorf("read Elasticsearch %s %s response: %w", method, path, err)
	}
	if len(raw) > maxResponse {
		return nil, fmt.Errorf("Elasticsearch %s %s response exceeds 64 MiB", method, path)
	}
	var out map[string]any
	decodeErr := json.Unmarshal(raw, &out)
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		failure, _ := out["error"].(map[string]any)
		kind, _ := failure["type"].(string)
		return nil, &esHTTPError{
			status: resp.StatusCode, kind: kind,
			detail: fmt.Sprintf("Elasticsearch %s %s: HTTP %d %.300s", method, path, resp.StatusCode, raw),
		}
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("decode Elasticsearch %s %s response: %w", method, path, decodeErr)
	}
	if out == nil {
		return nil, fmt.Errorf("Elasticsearch %s %s response must be a JSON object", method, path)
	}
	return out, nil
}

// A missing knowledge-base index is an empty store. Other failures must reach the caller.
func (e *es) read(ctx context.Context, method, path string, body any) (map[string]any, error) {
	out, err := e.do(ctx, method, path, body)
	if hasESStatus(err, http.StatusNotFound, "index_not_found_exception") {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	endpoint, _, _ := strings.Cut(path, "?")
	if strings.HasSuffix(endpoint, "/_search") {
		hits, _ := out["hits"].(map[string]any)
		if _, ok := hits["hits"].([]any); !ok {
			return nil, errors.New("Elasticsearch search response has no hits array")
		}
		shards, _ := out["_shards"].(map[string]any)
		if out["timed_out"] == true || out["terminated_early"] == true || asFloat(shards["failed"]) > 0 {
			return nil, errors.New("Elasticsearch returned incomplete search results")
		}
	} else if strings.HasSuffix(endpoint, "/_mget") {
		if _, ok := out["docs"].([]any); !ok {
			return nil, errors.New("Elasticsearch multi-get response has no docs array")
		}
	}
	return out, nil
}

func (e *es) bulk(ctx context.Context, lines []any) (map[string]any, error) {
	var buf bytes.Buffer
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			return nil, fmt.Errorf("encode Elasticsearch bulk request: %w", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	out, err := e.request(ctx, http.MethodPost, "/_bulk?refresh=wait_for", "application/x-ndjson", &buf)
	if err != nil {
		return nil, err
	}
	failed, ok := out["errors"].(bool)
	if !ok {
		return nil, errors.New("Elasticsearch bulk response has no errors flag")
	}
	items, ok := out["items"].([]any)
	if failed {
		return nil, fmt.Errorf("Elasticsearch bulk failed: %s", firstBulkError(items))
	}
	if !ok || len(items) != len(lines)/2 {
		return nil, fmt.Errorf("Elasticsearch bulk returned %d receipts for %d chunks", len(items), len(lines)/2)
	}
	for i, item := range items {
		result, _ := item.(map[string]any)
		index, _ := result["index"].(map[string]any)
		status := asFloat(index["status"])
		if index["error"] != nil || status < 200 || status >= 300 {
			return nil, fmt.Errorf("Elasticsearch bulk receipt %d did not acknowledge its chunk", i+1)
		}
	}
	return out, nil
}

// firstBulkError extracts the identifier and reason for the first item that failed.
func firstBulkError(items []any) string {
	for _, it := range items {
		m, _ := it.(map[string]any)
		for _, op := range m {
			om, _ := op.(map[string]any)
			if om == nil || om["error"] == nil {
				continue
			}
			eb, _ := json.Marshal(om["error"])
			return fmt.Sprintf("%v: %.400s", om["_id"], eb)
		}
	}
	return "no item error details in response"
}

func (e *es) deleteDoc(ctx context.Context, kbID, docID, refresh string) error {
	out, err := e.do(ctx, http.MethodPost, "/"+e.alias(kbID)+"/_delete_by_query?conflicts=proceed&refresh="+refresh,
		map[string]any{"query": map[string]any{"term": map[string]any{"doc_id": docID}}})
	if err != nil {
		return err
	}
	timedOut, hasTimeout := out["timed_out"].(bool)
	conflicts, hasConflicts := out["version_conflicts"].(float64)
	failures, hasFailures := out["failures"].([]any)
	if !hasTimeout || !hasConflicts || !hasFailures {
		return errors.New("Elasticsearch deletion response has no complete receipt")
	}
	if timedOut || conflicts > 0 || len(failures) > 0 {
		return fmt.Errorf("Elasticsearch deletion incomplete (timed out %t, conflicts %.0f, failures %d)", timedOut, conflicts, len(failures))
	}
	return nil
}

func (e *es) phys(kb string) string  { return e.ns + ".kb." + kb + ".v1" }
func (e *es) alias(kb string) string { return e.ns + ".kb." + kb }

// —— Filter construction (contract Filter → ES bool) ——

var coreFields = map[string]bool{"doc_id": true, "role": true, "parent_no": true, "child_no": true, "parent_id": true}

func fieldPath(f string) string {
	if coreFields[f] {
		return f
	}
	return "fields." + f
}

func buildBool(filters []schema.Filter, timeRange schema.TimeRange) map[string]any {
	var must, mustNot []any
	for _, f := range filters {
		field := f.Field
		if field == "" {
			continue
		}
		if f.Missing {
			absent := map[string]any{"bool": map[string]any{"must_not": []any{map[string]any{"exists": map[string]any{"field": fieldPath(field)}}}}}
			if field == "child_no" {
				// "Reading units only". Chunks indexed before chunkDoc stopped writing child_no on non-children carry
				// child_no 0 on parents too; role parent keeps them in. (General-mode chunks from then still carry it:
				// re-ingesting the document fixes those.)
				must = append(must, map[string]any{"bool": map[string]any{"minimum_should_match": 1,
					"should": []any{absent, map[string]any{"term": map[string]any{"role": "parent"}}}}})
				continue
			}
			mustNot = append(mustNot, map[string]any{"exists": map[string]any{"field": fieldPath(field)}})
			continue
		}
		if f.Gte != "" || f.Lte != "" {
			// Range on a metadata field: ES compares by the field's mapping (numbers numerically, dates as dates).
			rng := map[string]any{}
			if f.Gte != "" {
				rng["gte"] = f.Gte
			}
			if f.Lte != "" {
				rng["lte"] = f.Lte
			}
			clause := map[string]any{"range": map[string]any{fieldPath(field): rng}}
			if f.Exclude {
				mustNot = append(mustNot, clause)
			} else {
				must = append(must, clause)
			}
			continue
		}
		if len(f.Values) == 0 {
			continue
		}
		strs := make([]any, len(f.Values))
		for i, v := range f.Values {
			strs[i] = v
		}
		clause := map[string]any{"terms": map[string]any{fieldPath(field): strs}}
		if f.Exclude {
			mustNot = append(mustNot, clause)
		} else {
			must = append(must, clause)
		}
	}
	{
		rng := map[string]any{}
		if timeRange.From != "" {
			rng["gte"] = timeRange.From
		}
		if timeRange.To != "" {
			rng["lte"] = timeRange.To
		}
		if len(rng) > 0 {
			must = append(must, map[string]any{"range": map[string]any{"datetime": rng}})
		}
	}
	b := map[string]any{}
	if len(must) > 0 {
		b["filter"] = must
	}
	if len(mustNot) > 0 {
		b["must_not"] = mustNot
	}
	return map[string]any{"bool": b}
}

// —— Operation implementations ——

var analyzerChain = [][2]string{{"ik_max_word", "ik_smart"}, {"smartcn", "smartcn"}, {"standard", "standard"}}

func opKBCreate(ctx sokel.Ctx, in *KbCreateIn) (*KbCreateOut, error) {
	e, err := esOf(ctx)
	if err != nil {
		return nil, err
	}
	idx := e.phys(in.KbID)
	if _, err := e.do(ctx, "GET", "/"+idx, nil); err == nil {
		return &KbCreateOut{OK: true}, nil
	}
	fieldProps := map[string]any{}
	for _, f := range in.Fields {
		name := f.Field
		typ := f.Type
		if name == "" {
			continue
		}
		est := "keyword"
		switch typ {
		case "date":
			est = "date"
		case "number":
			est = "double"
		}
		fieldProps[name] = map[string]any{"type": est}
	}
	var lastErr error
	for _, an := range analyzerChain {
		text := map[string]any{"type": "text", "analyzer": an[0], "search_analyzer": an[1]}
		body := map[string]any{
			"settings": map[string]any{"number_of_shards": 1, "number_of_replicas": 0},
			"mappings": map[string]any{
				"_meta": map[string]any{"kbstore": "es", "analyzer": an[0]},
				// Undeclared metadata fields dynamically map to keyword — this guarantees that term
				// filtering works for "fields declared after the fact" (ES's default guess for a
				// dynamic string is text, which breaks terms filtering).
				"dynamic_templates": []any{map[string]any{
					"meta_fields_as_keyword": map[string]any{
						"path_match": "fields.*", "match_mapping_type": "string",
						"mapping": map[string]any{"type": "keyword"},
					},
				}},
				"properties": map[string]any{
					"content": text, "title": text, "summary": text,
					"datetime":      map[string]any{"type": "date", "format": "date_optional_time||yyyy-MM-dd HH:mm:ss||yyyy-MM-dd||epoch_millis"},
					"doc_id":        map[string]any{"type": "keyword"},
					"role":          map[string]any{"type": "keyword"},
					"parent_id":     map[string]any{"type": "keyword"},
					"parent_no":     map[string]any{"type": "integer"},
					"child_no":      map[string]any{"type": "integer"},
					"page_no":       map[string]any{"type": "integer"},
					"fields":        map[string]any{"properties": fieldProps, "dynamic": true},
					"images":        map[string]any{"type": "object", "enabled": false},             // legacy field (kept for read compatibility)
					"assets":        map[string]any{"type": "object", "enabled": false},             // block-level assets ({kind,url,…}), stored but not indexed
					"source_blocks": map[string]any{"type": "object", "enabled": false},             // provenance refs (block id/type/bbox), stored but not indexed
					"content_html":  map[string]any{"type": "text", "index": false, "norms": false}, // raw table HTML (for display), stored but not indexed
					"boundary":      map[string]any{"type": "keyword"},                              // cross-boundary child chunk direction (prev/next)
					"embedding":     map[string]any{"type": "dense_vector", "dims": in.Dims, "index": true, "similarity": "cosine"},
				},
			},
			"aliases": map[string]any{e.alias(in.KbID): map[string]any{}},
		}
		if _, err := e.do(ctx, "PUT", "/"+idx, body); err != nil {
			lastErr = err
			if strings.Contains(err.Error(), "analyzer") || strings.Contains(err.Error(), an[0]) {
				continue
			}
			return nil, err
		}
		if an[0] == "standard" {
			log.Printf("kb_create(%s): IK/smartcn 不可用退 standard——中文 BM25 质量受损", in.KbID)
		}
		return &KbCreateOut{OK: true}, nil
	}
	return nil, fmt.Errorf("建索引失败: %v", lastErr)
}

func opKBDrop(ctx sokel.Ctx, in *KbDropIn) (*KbDropOut, error) {
	e, err := esOf(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := e.do(ctx, "DELETE", "/"+e.phys(in.KbID), nil); err != nil && !hasESStatus(err, http.StatusNotFound, "") {
		return nil, err
	}
	return &KbDropOut{OK: true}, nil
}

func opUpsert(ctx sokel.Ctx, in *ChunksUpsertIn) (*ChunksUpsertOut, error) {
	e, err := esOf(ctx)
	if err != nil {
		return nil, err
	}
	// Whole-document replacement: clear the doc's existing chunks first.
	// Skipped when append — that's a later batch of the same document, and deleting would wipe out
	// what the earlier batch just wrote.
	if !in.Append {
		if err := e.deleteDoc(ctx, in.KbID, in.DocID, "false"); err != nil {
			return nil, err
		}
	}
	var lines []any
	for _, c := range in.Chunks {
		id := c.ID
		doc := chunkDoc(c)
		lines = append(lines, map[string]any{"index": map[string]any{"_index": e.alias(in.KbID), "_id": id}}, doc)
	}
	if len(lines) == 0 {
		return &ChunksUpsertOut{OK: true}, nil
	}
	if _, err := e.bulk(ctx, lines); err != nil {
		return nil, err
	}
	return &ChunksUpsertOut{OK: true, Count: len(in.Chunks)}, nil
}

func opDocDelete(ctx sokel.Ctx, in *DocDeleteIn) (*DocDeleteOut, error) {
	e, err := esOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := e.deleteDoc(ctx, in.KbID, in.DocID, "true"); err != nil {
		return nil, err
	}
	return &DocDeleteOut{OK: true}, nil
}

var srcFields = []string{"content", "title", "summary", "datetime", "doc_id", "role", "parent_id", "parent_no", "child_no", "page_no", "fields", "images", "assets", "source_blocks", "content_html", "boundary"}

func hitsOf(out map[string]any) []schema.Hit {
	var hits []schema.Hit
	ho, _ := out["hits"].(map[string]any)
	arr, _ := ho["hits"].([]any)
	for _, h := range arr {
		hm, _ := h.(map[string]any)
		if hm == nil {
			continue
		}
		hits = append(hits, schema.Hit{ID: asStr(hm["_id"]), Score: asFloat(hm["_score"]), Chunk: chunkOf(withID(hm))})
	}
	return hits
}

func withID(hm map[string]any) map[string]any {
	src, _ := hm["_source"].(map[string]any)
	if src == nil {
		src = map[string]any{}
	}
	src["id"] = hm["_id"]
	return src
}

func opVectorQuery(ctx sokel.Ctx, in *VectorQueryIn) (*VectorQueryOut, error) {
	e, err := esOf(ctx)
	if err != nil {
		return nil, err
	}
	knn := map[string]any{"field": "embedding", "query_vector": in.Embedding, "k": in.K, "num_candidates": in.K * 5, "filter": buildBool(in.Filters, in.TimeRange)}
	out, err := e.read(ctx, "POST", "/"+e.alias(in.KbID)+"/_search",
		map[string]any{"knn": knn, "size": in.K, "_source": srcFields})
	if err != nil {
		return nil, err
	}
	return &VectorQueryOut{Hits: hitsOf(out)}, nil
}

func opKeywordQuery(ctx sokel.Ctx, in *KeywordQueryIn) (*KeywordQueryOut, error) {
	e, err := esOf(ctx)
	if err != nil {
		return nil, err
	}
	boost := func(f string, d float64) float64 {
		if v, ok := in.FieldBoosts[f]; ok && v > 0 {
			return v
		}
		return d
	}
	fields := []string{
		fmt.Sprintf("title^%g", boost("title", 3)),
		fmt.Sprintf("summary^%g", boost("summary", 2)),
		fmt.Sprintf("content^%g", boost("content", 1)),
	}
	b := buildBool(in.Filters, in.TimeRange)["bool"].(map[string]any)
	b["must"] = []any{map[string]any{"multi_match": map[string]any{"query": in.Query, "fields": fields, "type": "best_fields"}}}
	if in.Recency.Pivot != "" {
		pivot, bst := in.Recency.Pivot, in.Recency.Boost
		if pivot == "" {
			pivot = "30d"
		}
		if bst <= 0 {
			bst = 2.0
		}
		b["should"] = []any{map[string]any{"distance_feature": map[string]any{"field": "datetime", "origin": "now", "pivot": pivot, "boost": bst}}}
	}
	out, err := e.read(ctx, "POST", "/"+e.alias(in.KbID)+"/_search",
		map[string]any{"query": map[string]any{"bool": b}, "size": in.K, "_source": srcFields})
	if err != nil {
		return nil, err
	}
	return &KeywordQueryOut{Hits: hitsOf(out)}, nil
}

func opBrowse(ctx sokel.Ctx, in *ChunksBrowseIn) (*ChunksBrowseOut, error) {
	e, err := esOf(ctx)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"query": buildBool(in.Filters, in.TimeRange),
		"sort": []any{
			map[string]any{"datetime": map[string]any{"order": "desc", "missing": "_last"}},
			map[string]any{"parent_no": map[string]any{"order": "asc"}},
			map[string]any{"child_no": map[string]any{"order": "asc", "missing": "_first"}},
		},
		"size": in.K, "from": in.Offset, "_source": srcFields,
	}
	out, err := e.read(ctx, "POST", "/"+e.alias(in.KbID)+"/_search", body)
	if err != nil {
		return nil, err
	}
	var chunks []schema.Chunk
	for _, h := range hitsOf(out) {
		chunks = append(chunks, h.Chunk)
	}
	return &ChunksBrowseOut{Chunks: chunks}, nil
}

func opMget(ctx sokel.Ctx, in *MgetIn) (*MgetOut, error) {
	// ES rejects an empty _mget with HTTP 400; no ids means nothing to fetch.
	if len(in.IDs) == 0 {
		return &MgetOut{Chunks: []schema.Chunk{}}, nil
	}
	e, err := esOf(ctx)
	if err != nil {
		return nil, err
	}
	// _mget's _source filtering can only go through the query parameter (a top-level _source in the
	// request body triggers a parsing_exception)
	out, err := e.read(ctx, "POST", "/"+e.alias(in.KbID)+"/_mget?_source="+strings.Join(srcFields, ","),
		map[string]any{"ids": in.IDs})
	if err != nil {
		return nil, err
	}
	var chunks []schema.Chunk
	docs, _ := out["docs"].([]any)
	if len(out) > 0 && len(docs) != len(in.IDs) {
		return nil, fmt.Errorf("Elasticsearch multi-get returned %d results for %d chunks", len(docs), len(in.IDs))
	}
	for _, d := range docs {
		dm, _ := d.(map[string]any)
		found, ok := dm["found"].(bool)
		if !ok || dm["error"] != nil {
			return nil, fmt.Errorf("Elasticsearch multi-get did not return a complete result for chunk %q", asStr(dm["_id"]))
		}
		if !found {
			continue
		}
		chunks = append(chunks, chunkOf(withID(dm)))
	}
	return &MgetOut{Chunks: chunks}, nil
}

// —— Bridging between structs and ES documents ——
// ES's read/write surface is naturally a map (the shape of _source is whatever the index decides),
// while the contract side uses concrete types. Centralizing the conversion here means business code
// doesn't have to scatter assertions like c["id"].(string) everywhere.

func asStr(v any) string {
	s, _ := v.(string)
	return s
}

func asFloat(v any) float64 {
	f, _ := v.(float64)
	return f
}

// chunkDoc: Chunk → ES document (drops id, since it's the _id and doesn't go into _source).
func chunkDoc(c schema.Chunk) map[string]any {
	b, _ := json.Marshal(c)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	delete(m, "id")
	// The contract carries child_no as an int, so "no child number" arrives as 0. Only a real child chunk has one
	// (role child, parent another chunk); written on parents and general-mode chunks it made "missing child_no"
	// (the platform's reading-units browse) match nothing.
	if c.Role != "child" || c.ParentID == c.ID {
		delete(m, "child_no")
	}
	return m
}

// chunkOf: ES document → Chunk. Undeclared fields land in Fields, interpreted per the knowledge
// base's configuration.
func chunkOf(m map[string]any) schema.Chunk {
	b, _ := json.Marshal(m)
	var c schema.Chunk
	_ = json.Unmarshal(b, &c)
	return c
}

// opHealthCheck checks the credential — connects to the cluster and reports version/cluster
// name/health color.
//
// When unavailable, returns ok=false + message, **not** an error: the platform treats an error as
// "this plugin can't run its health check", and ok=false as "the check concluded the plugin is
// unavailable" — the latter is what should be said here, and the raw upstream message (connection
// refused / 401 / certificate error) is the one genuinely useful thing for a human troubleshooting
// this.
func opHealthCheck(ctx sokel.Ctx, _ *HealthCheckIn) (*HealthCheckOut, error) {
	e, err := esOf(ctx)
	if err != nil {
		return &HealthCheckOut{Message: err.Error()}, nil
	}
	root, err := e.do(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return &HealthCheckOut{Message: err.Error()}, nil
	}
	out := &HealthCheckOut{OK: true}
	if v, ok := root["version"].(map[string]any); ok {
		out.Version, _ = v["number"].(string)
	}
	out.ClusterName, _ = root["cluster_name"].(string)
	// Cluster health is **extra intel**: failing to fetch it doesn't overturn the "it connects"
	// conclusion (a cluster with tightened permissions might not expose this endpoint).
	if h, herr := e.do(ctx, http.MethodGet, "/_cluster/health", nil); herr == nil {
		out.Status, _ = h["status"].(string)
	}
	st := out.Status
	if st == "" {
		st = "未知"
	}
	out.Message = fmt.Sprintf("连接正常（Elasticsearch %s，集群 %s，状态 %s）", out.Version, out.ClusterName, st)
	return out, nil
}
