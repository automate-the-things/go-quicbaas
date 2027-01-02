// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/rag"
)

type mockRAGClient struct {
	QueryFunc        func(ctx context.Context, req *rag.QueryRequest) (*rag.QueryResponse, error)
	BuildContextFunc func(ctx context.Context, req *rag.BuildContextRequest) (*rag.BuildContextResponse, error)
}

func (m *mockRAGClient) Query(ctx context.Context, req *rag.QueryRequest) (*rag.QueryResponse, error) {
	if m.QueryFunc != nil {
		return m.QueryFunc(ctx, req)
	}
	return &rag.QueryResponse{
		Context:     "Test context from RAG query",
		Tokens:      100,
		Truncated:   false,
		ResultCount: 5,
		Citations:   []rag.Citation{},
	}, nil
}

func (m *mockRAGClient) BuildContext(ctx context.Context, req *rag.BuildContextRequest) (*rag.BuildContextResponse, error) {
	if m.BuildContextFunc != nil {
		return m.BuildContextFunc(ctx, req)
	}
	return &rag.BuildContextResponse{
		Context:     "Built context from provided results",
		Tokens:      50,
		Truncated:   false,
		ResultCount: len(req.Results),
		Citations:   []rag.Citation{},
	}, nil
}

// mockRAGSDKClient implements quicbaas.Client for RAG testing.
type mockRAGSDKClient struct {
	ragClient *mockRAGClient
}

func (m *mockRAGSDKClient) KV() quicbaas.KVClient                                 { return nil }
func (m *mockRAGSDKClient) Batch() quicbaas.BatchClient                           { return nil }
func (m *mockRAGSDKClient) Transaction() quicbaas.TransactionClient               { return nil }
func (m *mockRAGSDKClient) Query() quicbaas.QueryClient                           { return nil }
func (m *mockRAGSDKClient) Cluster() quicbaas.ClusterClient                       { return nil }
func (m *mockRAGSDKClient) Health() quicbaas.HealthClient                         { return nil }
func (m *mockRAGSDKClient) Operations() quicbaas.OperationsClient                 { return nil }
func (m *mockRAGSDKClient) Cache() quicbaas.CacheClient                           { return nil }
func (m *mockRAGSDKClient) IAM() quicbaas.IAMClient                               { return nil }
func (m *mockRAGSDKClient) Vector() quicbaas.VectorClient                         { return nil }
func (m *mockRAGSDKClient) TimeSeries() quicbaas.TimeSeriesClient                 { return nil }
func (m *mockRAGSDKClient) Backup() quicbaas.BackupClient                         { return nil }
func (m *mockRAGSDKClient) ObjectStorage() quicbaas.ObjectStorageClient           { return nil }
func (m *mockRAGSDKClient) ObjectStorageAdmin() quicbaas.ObjectStorageAdminClient { return nil }
func (m *mockRAGSDKClient) ObjectTransfer() quicbaas.ObjectTransferClient         { return nil }
func (m *mockRAGSDKClient) ParameterStore() quicbaas.ParameterStoreClient         { return nil }
func (m *mockRAGSDKClient) Scheduler() quicbaas.SchedulerClient                   { return nil }
func (m *mockRAGSDKClient) Messaging() quicbaas.MessagingClient                   { return nil }
func (m *mockRAGSDKClient) Embedding() quicbaas.EmbeddingClient                   { return nil }
func (m *mockRAGSDKClient) Ollama() quicbaas.OllamaClient                         { return nil }
func (m *mockRAGSDKClient) Transport() quicbaas.Transport                         { return nil }
func (m *mockRAGSDKClient) CoreData() quicbaas.CoreDataService                    { return nil }
func (m *mockRAGSDKClient) ClusterMgmt() quicbaas.ClusterManagementService        { return nil }
func (m *mockRAGSDKClient) Security() quicbaas.SecurityService                    { return nil }
func (m *mockRAGSDKClient) Identity() quicbaas.IdentityService                    { return nil }
func (m *mockRAGSDKClient) Search() quicbaas.SearchService                        { return nil }
func (m *mockRAGSDKClient) Storage() quicbaas.StorageService                      { return nil }
func (m *mockRAGSDKClient) Async() quicbaas.AsyncService                          { return nil }
func (m *mockRAGSDKClient) AI() quicbaas.AIService                                { return nil }
func (m *mockRAGSDKClient) QRDBData() (quicbaas.QRDBDataService, error)           { return nil, nil }

func (m *mockRAGSDKClient) DataStore() (quicbaas.QRDBKVStore, error) { return nil, nil }

func (m *mockRAGSDKClient) BarrierCeremonyMgmt() quicbaas.BarrierCeremonyService  { return nil }
func (m *mockRAGSDKClient) TenantMgmtService() quicbaas.TenantService             { return nil }
func (m *mockRAGSDKClient) Compute() quicbaas.ComputeService                      { return nil }
func (m *mockRAGSDKClient) Barrier() (quicbaas.QRDBBarrierClient, error)          { return nil, nil }
func (m *mockRAGSDKClient) BarrierCeremony() (quicbaas.QRDBCeremonyClient, error) { return nil, nil }
func (m *mockRAGSDKClient) SealStore() (quicbaas.QRDBSealStoreClient, error)      { return nil, nil }
func (m *mockRAGSDKClient) TenantMgmt() (quicbaas.QRDBTenantClient, error)        { return nil, nil }
func (m *mockRAGSDKClient) CustodianGroup() (quicbaas.QRDBCustodianGroupClient, error) {
	return nil, nil
}
func (m *mockRAGSDKClient) Share() (quicbaas.QRDBShareClient, error)               { return nil, nil }
func (m *mockRAGSDKClient) QRDBCluster() (*quicbaas.QRDBClusterClient, error)      { return nil, nil }
func (m *mockRAGSDKClient) QRDBMembership() (quicbaas.QRDBMembershipClient, error) { return nil, nil }
func (m *mockRAGSDKClient) QRDBRebalance() (quicbaas.QRDBRebalanceClient, error)   { return nil, nil }

func (m *mockRAGSDKClient) RAG() quicbaas.RAGClient {
	if m.ragClient != nil {
		return m.ragClient
	}
	return &mockRAGClient{}
}

func (m *mockRAGSDKClient) Close() error {
	return nil
}

func (m *mockRAGSDKClient) Project() quicbaas.ProjectClient                 { return nil }
func (m *mockRAGSDKClient) SDLC() quicbaas.SDLCClient                       { return nil }
func (m *mockRAGSDKClient) Prompts() quicbaas.PromptsClient                 { return nil }
func (m *mockRAGSDKClient) Agents() quicbaas.AgentsClient                   { return nil }
func (m *mockRAGSDKClient) PolicyDocuments() quicbaas.PolicyDocumentsClient { return nil }
func (m *mockRAGSDKClient) Account() quicbaas.AccountClient                 { return nil }

func (m *mockRAGSDKClient) Orchestrator() quicbaas.OrchestratorClient { return nil }

// saveAndRestoreRAGState saves and returns a function to restore RAG-related global state.
func saveAndRestoreRAGState(t *testing.T) func() {
	savedFactory := sdkClientFactory
	savedTimeout := globalTimeout
	savedOutputFormat := outputFormat
	savedNamespace := ragNamespace
	savedTopK := ragTopK
	savedMaxTokens := ragMaxTokens
	savedMinScore := ragMinScore
	savedModel := ragModel
	savedTemplate := ragTemplate
	savedIncludeCitations := ragIncludeCitations
	savedResultsFile := ragResultsFile
	savedTruncationStrategy := ragTruncationStrategy

	return func() {
		sdkClientFactory = savedFactory
		globalTimeout = savedTimeout
		outputFormat = savedOutputFormat
		ragNamespace = savedNamespace
		ragTopK = savedTopK
		ragMaxTokens = savedMaxTokens
		ragMinScore = savedMinScore
		ragModel = savedModel
		ragTemplate = savedTemplate
		ragIncludeCitations = savedIncludeCitations
		ragResultsFile = savedResultsFile
		ragTruncationStrategy = savedTruncationStrategy
	}
}

func TestNewRAGCommands(t *testing.T) {
	cmd := newRAGCommands()

	require.NotNil(t, cmd)
	assert.Equal(t, "rag", cmd.Use)
	assert.Contains(t, cmd.Short, "Retrieval-Augmented Generation")
	assert.Contains(t, cmd.Long, "RAG operations are supported on all transports")

	// Verify subcommands are registered
	subcommands := cmd.Commands()
	commandNames := make([]string, len(subcommands))
	for i, subcmd := range subcommands {
		commandNames[i] = subcmd.Name()
	}

	assert.Contains(t, commandNames, "query", "query command should be registered")
	assert.Contains(t, commandNames, "context", "context command should be registered")
}

func TestNewRAGQueryCommand(t *testing.T) {
	cmd := newRAGQueryCommand()

	require.NotNil(t, cmd)
	assert.Equal(t, "query <query-text>", cmd.Use)
	assert.Contains(t, cmd.Short, "all-in-one RAG query")

	// Check flags are defined
	flags := cmd.Flags()

	namespaceFlag := flags.Lookup("namespace")
	require.NotNil(t, namespaceFlag)

	topKFlag := flags.Lookup("top-k")
	require.NotNil(t, topKFlag)
	assert.Equal(t, "10", topKFlag.DefValue)

	maxTokensFlag := flags.Lookup("max-tokens")
	require.NotNil(t, maxTokensFlag)
	assert.Equal(t, "4000", maxTokensFlag.DefValue)

	minScoreFlag := flags.Lookup("min-score")
	require.NotNil(t, minScoreFlag)
	assert.Equal(t, "0.7", minScoreFlag.DefValue)

	templateFlag := flags.Lookup("template")
	require.NotNil(t, templateFlag)
	assert.Equal(t, "markdown", templateFlag.DefValue)

	citationsFlag := flags.Lookup("include-citations")
	require.NotNil(t, citationsFlag)
	assert.Equal(t, "false", citationsFlag.DefValue)
}

func TestNewRAGContextCommand(t *testing.T) {
	cmd := newRAGContextCommand()

	require.NotNil(t, cmd)
	assert.Equal(t, "context", cmd.Use)
	assert.Contains(t, cmd.Short, "Build context")

	// Check flags are defined
	flags := cmd.Flags()

	resultsFlag := flags.Lookup("results")
	require.NotNil(t, resultsFlag)

	maxTokensFlag := flags.Lookup("max-tokens")
	require.NotNil(t, maxTokensFlag)
	assert.Equal(t, "4000", maxTokensFlag.DefValue)

	truncationFlag := flags.Lookup("truncation")
	require.NotNil(t, truncationFlag)
	assert.Equal(t, "smart", truncationFlag.DefValue)
}

func TestRunRAGQueryCommand_Success(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	var capturedReq *rag.QueryRequest

	// Set up mock
	mockRAG := &mockRAGClient{
		QueryFunc: func(ctx context.Context, req *rag.QueryRequest) (*rag.QueryResponse, error) {
			capturedReq = req
			return &rag.QueryResponse{
				Context:     "Query result context",
				Tokens:      150,
				Truncated:   false,
				ResultCount: 3,
				Citations: []rag.Citation{
					{Index: 1, FilePath: "file1.go", StartLine: 10, EndLine: 20, Score: 0.95},
				},
			}, nil
		},
	}

	sdkClientFactory = func() (quicbaas.Client, error) {
		return &mockRAGSDKClient{ragClient: mockRAG}, nil
	}

	globalTimeout = 30 * time.Second
	outputFormat = "json"

	// Create command first (this resets flag variables to defaults)
	cmd := newRAGQueryCommand()

	// Set command flags AFTER creating the command (StringVar resets variables to defaults)
	ragNamespace = "test-namespace"
	ragTopK = 10
	ragMaxTokens = 4000
	ragMinScore = 0.7
	ragTemplate = "markdown"
	ragIncludeCitations = true

	err := runRAGQueryCommand(cmd, []string{"test query"})

	require.NoError(t, err)
	require.NotNil(t, capturedReq)
	assert.Equal(t, "test query", capturedReq.Query)
	assert.Equal(t, "test-namespace", capturedReq.Namespace)
	assert.Equal(t, 10, capturedReq.TopK)
}

// TestRunRAGQueryCommand_MinScoreFlag checks that an explicit --min-score 0
// is sent as set, so the server disables the similarity filter instead of
// applying its default, and that an unset flag is not marked as set.
func TestRunRAGQueryCommand_MinScoreFlag(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	var capturedReq *rag.QueryRequest
	mockRAG := &mockRAGClient{
		QueryFunc: func(ctx context.Context, req *rag.QueryRequest) (*rag.QueryResponse, error) {
			capturedReq = req
			return &rag.QueryResponse{Context: "ctx"}, nil
		},
	}
	sdkClientFactory = func() (quicbaas.Client, error) {
		return &mockRAGSDKClient{ragClient: mockRAG}, nil
	}
	globalTimeout = 30 * time.Second
	outputFormat = "json"

	cmd := newRAGQueryCommand()
	ragNamespace = "test-namespace"
	require.NoError(t, cmd.Flags().Set("min-score", "0"))
	require.NoError(t, runRAGQueryCommand(cmd, []string{"test query"}))
	require.NotNil(t, capturedReq)
	assert.Equal(t, float32(0), capturedReq.MinScore)
	assert.True(t, capturedReq.MinScoreSet, "an explicit --min-score 0 is sent")

	capturedReq = nil
	cmd = newRAGQueryCommand()
	ragNamespace = "test-namespace"
	require.NoError(t, runRAGQueryCommand(cmd, []string{"test query"}))
	require.NotNil(t, capturedReq)
	assert.False(t, capturedReq.MinScoreSet, "an unset --min-score keeps the server default")
	assert.Zero(t, capturedReq.MinScore, "an unset --min-score sends no threshold")
}

// TestRunRAGQueryCommand_MinScoreOnTheWire drives the query command through
// the SDK's REST transport and checks the request body: an omitted
// --min-score sends no min_score at all, an explicit 0 sends 0.
func TestRunRAGQueryCommand_MinScoreOnTheWire(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	var bodies []map[string]json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var raw map[string]json.RawMessage
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.NoError(t, json.Unmarshal(body, &raw))
		bodies = append(bodies, raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"context":"","tokens":0,"truncated":false,"result_count":0}`))
	}))
	defer server.Close()

	sdkClientFactory = func() (quicbaas.Client, error) {
		return quicbaas.NewClient(server.URL, quicbaas.WithREST())
	}
	globalTimeout = 30 * time.Second
	outputFormat = "json"

	cmd := newRAGQueryCommand()
	ragNamespace = "test-namespace"
	require.NoError(t, runRAGQueryCommand(cmd, []string{"omitted"}))

	cmd = newRAGQueryCommand()
	ragNamespace = "test-namespace"
	require.NoError(t, cmd.Flags().Set("min-score", "0"))
	require.NoError(t, runRAGQueryCommand(cmd, []string{"explicit zero"}))

	require.Len(t, bodies, 2)
	_, sent := bodies[0]["min_score"]
	assert.False(t, sent, "an omitted --min-score sends no min_score: %v", bodies[0])
	zero, sent := bodies[1]["min_score"]
	require.True(t, sent, "an explicit --min-score 0 is sent")
	assert.JSONEq(t, "0", string(zero))
}

func TestRunRAGQueryCommand_EmptyQuery(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	sdkClientFactory = func() (quicbaas.Client, error) {
		return &mockRAGSDKClient{}, nil
	}

	globalTimeout = 30 * time.Second

	cmd := newRAGQueryCommand()
	ragNamespace = "test-namespace"

	err := runRAGQueryCommand(cmd, []string{""})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "query text cannot be empty")
}

func TestRunRAGContextCommand_Success(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	// Create temporary results file FIRST
	results := []struct {
		Content  string            `json:"content"`
		Score    float32           `json:"score"`
		Metadata map[string]string `json:"metadata,omitempty"`
	}{
		{Content: "Test content 1", Score: 0.9, Metadata: map[string]string{"file": "test.go"}},
		{Content: "Test content 2", Score: 0.85, Metadata: nil},
	}

	jsonData, err := json.Marshal(results)
	require.NoError(t, err)

	tmpFile, err := os.CreateTemp("", "rag-results-*.json")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())

	_, err = tmpFile.Write(jsonData)
	require.NoError(t, err)
	err = tmpFile.Close()
	require.NoError(t, err)

	var capturedReq *rag.BuildContextRequest

	// Set up mock
	mockRAG := &mockRAGClient{
		BuildContextFunc: func(ctx context.Context, req *rag.BuildContextRequest) (*rag.BuildContextResponse, error) {
			capturedReq = req
			return &rag.BuildContextResponse{
				Context:     "Built context from results",
				Tokens:      75,
				Truncated:   false,
				ResultCount: 2,
			}, nil
		},
	}

	sdkClientFactory = func() (quicbaas.Client, error) {
		return &mockRAGSDKClient{ragClient: mockRAG}, nil
	}

	globalTimeout = 30 * time.Second
	outputFormat = "json"

	// Create command first (this resets flag variables to defaults)
	cmd := newRAGContextCommand()

	// Set all state AFTER creating the command (StringVar resets variables to defaults)
	ragResultsFile = tmpFile.Name()
	ragMaxTokens = 4000
	ragTemplate = "markdown"
	ragTruncationStrategy = "smart"
	ragIncludeCitations = false

	err = runRAGContextCommand(cmd, []string{})

	require.NoError(t, err)
	require.NotNil(t, capturedReq)
	assert.Equal(t, 2, len(capturedReq.Results))
	assert.Equal(t, "Test content 1", capturedReq.Results[0].Content)
}

func TestRunRAGContextCommand_InvalidJSON(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	// Create temporary file with invalid JSON
	tmpFile, err := os.CreateTemp("", "rag-results-*.json")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())

	_, err = tmpFile.WriteString("invalid json")
	require.NoError(t, err)
	err = tmpFile.Close()
	require.NoError(t, err)

	sdkClientFactory = func() (quicbaas.Client, error) {
		return &mockRAGSDKClient{}, nil
	}

	globalTimeout = 30 * time.Second

	cmd := newRAGContextCommand()
	ragResultsFile = tmpFile.Name()

	err = runRAGContextCommand(cmd, []string{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse results JSON")
}

func TestRunRAGContextCommand_EmptyResults(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	// Create temporary file with empty results array
	tmpFile, err := os.CreateTemp("", "rag-results-*.json")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())

	_, err = tmpFile.WriteString("[]")
	require.NoError(t, err)
	err = tmpFile.Close()
	require.NoError(t, err)

	sdkClientFactory = func() (quicbaas.Client, error) {
		return &mockRAGSDKClient{}, nil
	}

	globalTimeout = 30 * time.Second

	cmd := newRAGContextCommand()
	ragResultsFile = tmpFile.Name()

	err = runRAGContextCommand(cmd, []string{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "results file contains no results")
}

func TestRunRAGContextCommand_FileNotFound(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	sdkClientFactory = func() (quicbaas.Client, error) {
		return &mockRAGSDKClient{}, nil
	}

	globalTimeout = 30 * time.Second

	cmd := newRAGContextCommand()
	ragResultsFile = "/nonexistent/path/results.json"

	err := runRAGContextCommand(cmd, []string{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read results file")
}

func TestCreateRAGClient(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	mockRAG := &mockRAGClient{}
	sdkClientFactory = func() (quicbaas.Client, error) {
		return &mockRAGSDKClient{ragClient: mockRAG}, nil
	}

	client, err := createRAGClient()
	require.NoError(t, err)
	assert.NotNil(t, client)
}

func TestFormatRAGQueryResponse_TableFormat(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	outputFormat = "table"

	resp := &rag.QueryResponse{
		Context:     "Test context",
		Tokens:      100,
		Truncated:   false,
		ResultCount: 5,
		Citations: []rag.Citation{
			{Index: 1, FilePath: "file.go", StartLine: 10, EndLine: 20, Score: 0.9},
		},
	}

	err := formatRAGQueryResponse(resp)
	assert.NoError(t, err)
}

func TestFormatRAGQueryResponse_JSONFormat(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	outputFormat = "json"

	resp := &rag.QueryResponse{
		Context:     "Test context",
		Tokens:      100,
		Truncated:   true,
		ResultCount: 3,
	}

	err := formatRAGQueryResponse(resp)
	assert.NoError(t, err)
}

func TestFormatRAGBuildContextResponse_TableFormat(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	outputFormat = "table"

	resp := &rag.BuildContextResponse{
		Context:     "Built context",
		Tokens:      50,
		Truncated:   false,
		ResultCount: 2,
	}

	err := formatRAGBuildContextResponse(resp)
	assert.NoError(t, err)
}

func TestFormatRAGBuildContextResponse_YAMLFormat(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	outputFormat = "yaml"

	resp := &rag.BuildContextResponse{
		Context:     "Built context",
		Tokens:      50,
		Truncated:   false,
		ResultCount: 2,
		Citations: []rag.Citation{
			{Index: 1, FilePath: "test.go", StartLine: 1, EndLine: 10, Score: 0.85},
		},
	}

	err := formatRAGBuildContextResponse(resp)
	assert.NoError(t, err)
}

func TestRunRAGQueryCommand_ClientError(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	// Set up mock to return error when creating client
	sdkClientFactory = func() (quicbaas.Client, error) {
		return nil, assert.AnError
	}

	globalTimeout = 30 * time.Second

	cmd := newRAGQueryCommand()
	ragNamespace = "test-namespace"

	err := runRAGQueryCommand(cmd, []string{"test query"})

	require.Error(t, err)
}

func TestRunRAGContextCommand_ClientError(t *testing.T) {
	restore := saveAndRestoreRAGState(t)
	defer restore()

	// Create temporary results file
	tmpFile, err := os.CreateTemp("", "rag-results-*.json")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())

	_, err = tmpFile.WriteString(`[{"content": "test", "score": 0.9}]`)
	require.NoError(t, err)
	err = tmpFile.Close()
	require.NoError(t, err)

	// Set up mock to return error when creating client
	sdkClientFactory = func() (quicbaas.Client, error) {
		return nil, assert.AnError
	}

	globalTimeout = 30 * time.Second

	cmd := newRAGContextCommand()
	ragResultsFile = tmpFile.Name()

	err = runRAGContextCommand(cmd, []string{})

	require.Error(t, err)
}
