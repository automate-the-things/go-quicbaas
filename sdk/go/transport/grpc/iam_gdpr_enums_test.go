// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestGDPREnumsMapByName pins that every proto state reads as the SDK state of
// the same name. The two sides number their enums differently, and a value the
// SDK does not know reads as "unknown", never as a real state.
func TestGDPREnumsMapByName(t *testing.T) {
	t.Run("ConsentStatus", func(t *testing.T) {
		for _, tc := range []struct {
			proto iampb.ConsentStatus
			want  iam.ConsentStatus
			name  string
		}{
			{iampb.ConsentStatus_CONSENT_STATUS_UNSPECIFIED, -1, "unknown"},
			{iampb.ConsentStatus_CONSENT_STATUS_GRANTED, iam.ConsentStatusGranted, "granted"},
			{iampb.ConsentStatus_CONSENT_STATUS_DENIED, iam.ConsentStatusDenied, "denied"},
			{iampb.ConsentStatus_CONSENT_STATUS_WITHDRAWN, iam.ConsentStatusWithdrawn, "withdrawn"},
			{iampb.ConsentStatus_CONSENT_STATUS_PENDING, iam.ConsentStatusPending, "pending"},
			{iampb.ConsentStatus(99), -1, "unknown"},
		} {
			got := convertProtoConsentStatus(tc.proto)
			assert.Equal(t, tc.want, got, "%v", tc.proto)
			assert.Equal(t, tc.name, got.String(), "%v", tc.proto)
		}
	})

	t.Run("ExportFormat", func(t *testing.T) {
		for _, tc := range []struct {
			proto iampb.DataExportFormat
			want  iam.ExportFormat
			name  string
		}{
			{iampb.DataExportFormat_DATA_EXPORT_FORMAT_UNSPECIFIED, -1, "unknown"},
			{iampb.DataExportFormat_DATA_EXPORT_FORMAT_JSON, iam.ExportFormatJSON, "json"},
			{iampb.DataExportFormat_DATA_EXPORT_FORMAT_CSV, iam.ExportFormatCSV, "csv"},
			{iampb.DataExportFormat_DATA_EXPORT_FORMAT_XML, iam.ExportFormatXML, "xml"},
			{iampb.DataExportFormat(99), -1, "unknown"},
		} {
			request := convertProtoDataExportRequestToSDK(&iampb.DataExportRequest{Format: tc.proto}).Format
			assert.Equal(t, tc.want, request, "export request: %v", tc.proto)
			assert.Equal(t, tc.name, request.String(), "export request: %v", tc.proto)

			export := convertProtoUserDataExportToSDK(&iampb.UserDataExport{
				ExportMetadata: &iampb.ExportMetadata{Format: tc.proto},
			}).Format
			assert.Equal(t, tc.want, export, "user data export: %v", tc.proto)
			assert.Equal(t, tc.name, export.String(), "user data export: %v", tc.proto)
		}
	})

	t.Run("ExportStatus", func(t *testing.T) {
		for _, tc := range []struct {
			proto iampb.DataExportStatus
			want  iam.ExportStatus
			name  string
		}{
			{iampb.DataExportStatus_DATA_EXPORT_STATUS_UNSPECIFIED, -1, "unknown"},
			{iampb.DataExportStatus_DATA_EXPORT_STATUS_PENDING, iam.ExportStatusPending, "pending"},
			{iampb.DataExportStatus_DATA_EXPORT_STATUS_PROCESSING, iam.ExportStatusProcessing, "processing"},
			{iampb.DataExportStatus_DATA_EXPORT_STATUS_COMPLETED, iam.ExportStatusCompleted, "completed"},
			{iampb.DataExportStatus_DATA_EXPORT_STATUS_FAILED, iam.ExportStatusFailed, "failed"},
			{iampb.DataExportStatus_DATA_EXPORT_STATUS_EXPIRED, iam.ExportStatusExpired, "expired"},
			{iampb.DataExportStatus(99), -1, "unknown"},
		} {
			got := convertProtoDataExportRequestToSDK(&iampb.DataExportRequest{Status: tc.proto}).Status
			assert.Equal(t, tc.want, got, "%v", tc.proto)
			assert.Equal(t, tc.name, got.String(), "%v", tc.proto)
		}
	})

	t.Run("DeletionStatus", func(t *testing.T) {
		for _, tc := range []struct {
			proto iampb.DeletionStatus
			want  iam.DeletionStatus
			name  string
		}{
			{iampb.DeletionStatus_DELETION_STATUS_UNSPECIFIED, -1, "unknown"},
			{iampb.DeletionStatus_DELETION_STATUS_PENDING, iam.DeletionStatusPending, "pending"},
			{iampb.DeletionStatus_DELETION_STATUS_PROCESSING, iam.DeletionStatusProcessing, "processing"},
			{iampb.DeletionStatus_DELETION_STATUS_COMPLETED, iam.DeletionStatusCompleted, "completed"},
			{iampb.DeletionStatus_DELETION_STATUS_FAILED, iam.DeletionStatusFailed, "failed"},
			{iampb.DeletionStatus_DELETION_STATUS_CANCELLED, iam.DeletionStatusCancelled, "cancelled"},
			{iampb.DeletionStatus(99), -1, "unknown"},
		} {
			got := convertProtoDataDeletionRequestToSDK(&iampb.DataDeletionRequest{Status: tc.proto}).Status
			assert.Equal(t, tc.want, got, "%v", tc.proto)
			assert.Equal(t, tc.name, got.String(), "%v", tc.proto)
		}
	})
}

// recordingExportServer records the RequestExport request it is sent.
type recordingExportServer struct {
	fakeIAMServer
	got *iampb.RequestExportRequest
}

func (s *recordingExportServer) RequestExport(_ context.Context, req *iampb.RequestExportRequest) (*iampb.DataExportRequest, error) {
	s.got = req
	return sampleExportReq(), nil
}

// TestRequestExport_SendsFormatAndCategories drives the SDK client over a real
// gRPC connection: the format and both category lists reach the server.
func TestRequestExport_SendsFormatAndCategories(t *testing.T) {
	for _, tc := range []struct {
		format iam.ExportFormat
		want   iampb.DataExportFormat
	}{
		{iam.ExportFormatCSV, iampb.DataExportFormat_DATA_EXPORT_FORMAT_CSV},
		{iam.ExportFormatJSON, iampb.DataExportFormat_DATA_EXPORT_FORMAT_JSON},
		{iam.ExportFormatXML, iampb.DataExportFormat_DATA_EXPORT_FORMAT_XML},
	} {
		t.Run(tc.format.String(), func(t *testing.T) {
			server := &recordingExportServer{}
			srv := newHandlerServer(t, func(s *grpc.Server) {
				iampb.RegisterIAMServiceServer(s, server)
				iampb.RegisterAuditServiceServer(s, &iampb.UnimplementedAuditServiceServer{})
				iampb.RegisterSessionServiceServer(s, &iampb.UnimplementedSessionServiceServer{})
			})
			tr := &Transport{cfg: &transport.Config{Timeout: 5 * time.Second}, conn: srv.dial(t)}

			_, err := iam.NewGDPRClient(tr).RequestExport(context.Background(), "t1", "u1", &iam.ExportRequest{
				Format:            tc.format,
				IncludeCategories: []string{"profile", "sessions"},
				ExcludeCategories: []string{"audit"},
			})
			require.NoError(t, err)
			require.NotNil(t, server.got, "no request reached the server")
			assert.Equal(t, "t1", server.got.TenantId)
			assert.Equal(t, "u1", server.got.UserId)
			assert.Equal(t, tc.want, server.got.Format)
			assert.Equal(t, []string{"profile", "sessions"}, server.got.IncludeCategories)
			assert.Equal(t, []string{"audit"}, server.got.ExcludeCategories)
		})
	}
}

// recordingExportClient records the RequestExport request that reaches the
// wire.
type recordingExportClient struct {
	iampb.IAMServiceClient
	got *iampb.RequestExportRequest
}

func (c *recordingExportClient) RequestExport(_ context.Context, in *iampb.RequestExportRequest, _ ...grpc.CallOption) (*iampb.DataExportRequest, error) {
	c.got = in
	return &iampb.DataExportRequest{Id: "ex1", TenantId: in.TenantId, UserId: in.UserId}, nil
}

// TestHandleRequestExport_FormatForms pins the forms a format may take: a name
// or the proto number, at the top level or inside "export". Anything else is
// refused before a request is sent.
func TestHandleRequestExport_FormatForms(t *testing.T) {
	const (
		unspecified = iampb.DataExportFormat_DATA_EXPORT_FORMAT_UNSPECIFIED
		jsonFormat  = iampb.DataExportFormat_DATA_EXPORT_FORMAT_JSON
		csvFormat   = iampb.DataExportFormat_DATA_EXPORT_FORMAT_CSV
		xmlFormat   = iampb.DataExportFormat_DATA_EXPORT_FORMAT_XML
	)
	nested := func(format interface{}) map[string]interface{} {
		return map[string]interface{}{"format": format}
	}

	for _, tc := range []struct {
		name string
		req  map[string]interface{}
		want iampb.DataExportFormat
	}{
		{"top-level json", map[string]interface{}{"format": "json"}, jsonFormat},
		{"top-level csv", map[string]interface{}{"format": "csv"}, csvFormat},
		{"top-level xml", map[string]interface{}{"format": "xml"}, xmlFormat},
		{"top-level 1", map[string]interface{}{"format": 1}, jsonFormat},
		{"top-level 2", map[string]interface{}{"format": int32(2)}, csvFormat},
		{"top-level 3 from JSON", map[string]interface{}{"format": float64(3)}, xmlFormat},
		{"missing", map[string]interface{}{}, unspecified},
		{"zero", map[string]interface{}{"format": 0}, unspecified},
		{"missing in both places", map[string]interface{}{"export": map[string]interface{}{}}, unspecified},
		{"top-level wins over nested", map[string]interface{}{"format": "csv", "export": nested("xml")}, csvFormat},
		{"nested fills a missing top level", map[string]interface{}{"export": nested("xml")}, xmlFormat},
		{"nested fills a zero top level", map[string]interface{}{"format": 0, "export": nested("csv")}, csvFormat},
		{"nested fills an empty top level", map[string]interface{}{"format": "", "export": nested("csv")}, csvFormat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req["tenant_id"] = "t1"
			tc.req["user_id"] = "u1"
			client := &recordingExportClient{}

			_, err := (&iamHandler{}).handleRequestExport(context.Background(), client, tc.req)
			require.NoError(t, err)
			require.NotNil(t, client.got, "no request reached the wire")
			assert.Equal(t, tc.want, client.got.Format)
		})
	}

	for _, tc := range []struct {
		name string
		req  map[string]interface{}
	}{
		{"unknown string", map[string]interface{}{"format": "pdf"}},
		{"empty string", map[string]interface{}{"format": ""}},
		{"integer above the range", map[string]interface{}{"format": 4}},
		{"negative integer", map[string]interface{}{"format": -1}},
		{"integer that wraps to 1 in 32 bits", map[string]interface{}{"format": int64(1<<32 + 1)}},
		{"fraction", map[string]interface{}{"format": 1.5}},
		{"fraction below one", map[string]interface{}{"format": 0.5, "export": nested("csv")}},
		{"32-bit fraction", map[string]interface{}{"format": float32(2.5)}},
		{"boolean", map[string]interface{}{"format": true}},
		{"nested unknown string", map[string]interface{}{"export": nested("unknown")}},
		{"unknown top level over a valid nested", map[string]interface{}{"format": "pdf", "export": nested("csv")}},
	} {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			tc.req["tenant_id"] = "t1"
			tc.req["user_id"] = "u1"
			client := &recordingExportClient{}

			_, err := (&iamHandler{}).handleRequestExport(context.Background(), client, tc.req)
			assert.True(t, sdkerrors.IsInvalidInput(err), "want an invalid input error, got %v", err)
			assert.Nil(t, client.got, "a refused format must not reach the wire")
		})
	}
}
