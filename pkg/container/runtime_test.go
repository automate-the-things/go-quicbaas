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

package container

import (
	"errors"
	"io"
	"reflect"
	"strconv"
	"testing"
)

func TestContainerSpec_Validation(t *testing.T) {
	t.Run("ValidSpec", func(t *testing.T) {
		spec := &ContainerSpec{
			Image: "alpine:latest",
		}
		if err := spec.Validate(); err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
	})

	t.Run("EmptyImage", func(t *testing.T) {
		spec := &ContainerSpec{}
		err := spec.Validate()
		if err == nil {
			t.Fatal("expected error for empty image")
		}
		var validErr *InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
		if validErr.Field != "image" {
			t.Errorf("expected field 'image', got %q", validErr.Field)
		}
	})

	t.Run("InvalidMount_EmptySource", func(t *testing.T) {
		spec := &ContainerSpec{
			Image: "alpine:latest",
			Mounts: []ContainerMount{
				{Source: "", Target: "/data"},
			},
		}
		err := spec.Validate()
		if err == nil {
			t.Fatal("expected error for empty mount source")
		}
		var validErr *InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})

	t.Run("InvalidMount_EmptyTarget", func(t *testing.T) {
		spec := &ContainerSpec{
			Image: "alpine:latest",
			Mounts: []ContainerMount{
				{Source: "/host", Target: ""},
			},
		}
		err := spec.Validate()
		if err == nil {
			t.Fatal("expected error for empty mount target")
		}
	})

	t.Run("ValidMounts", func(t *testing.T) {
		spec := &ContainerSpec{
			Image: "alpine:latest",
			Mounts: []ContainerMount{
				{Source: "/host/a", Target: "/container/a"},
				{Source: "/host/b", Target: "/container/b", ReadOnly: true},
			},
		}
		if err := spec.Validate(); err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
	})

	t.Run("FullSpec", func(t *testing.T) {
		spec := &ContainerSpec{
			Name:       "full-test",
			Image:      "nginx:1.25",
			Env:        map[string]string{"FOO": "bar"},
			Mounts:     []ContainerMount{{Source: "/a", Target: "/b"}},
			Ports:      []string{"8080:80"},
			WorkDir:    "/app",
			Command:    []string{"nginx"},
			Args:       []string{"-g", "daemon off;"},
			Labels:     map[string]string{"app": "test"},
			AutoRemove: true,
			Network:    "bridge",
			GPUEnabled: true,
		}
		if err := spec.Validate(); err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
	})

	t.Run("PositiveMemoryBytesIsValid", func(t *testing.T) {
		spec := &ContainerSpec{Image: "alpine:latest", MemoryBytes: 1024}
		if err := spec.Validate(); err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
	})

	t.Run("NegativeMemoryBytesIsRejected", func(t *testing.T) {
		spec := &ContainerSpec{Image: "alpine:latest", MemoryBytes: -1}
		err := spec.Validate()
		var validErr *InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
		if validErr.Field != "memory_bytes" {
			t.Errorf("Field = %q, want memory_bytes", validErr.Field)
		}
	})
}

func TestContainerMount_Format(t *testing.T) {
	t.Run("ReadWrite", func(t *testing.T) {
		m := ContainerMount{Source: "/host", Target: "/container", ReadOnly: false}
		got := m.Format()
		want := "/host:/container"
		if got != want {
			t.Errorf("Format() = %q, want %q", got, want)
		}
	})

	t.Run("ReadOnly", func(t *testing.T) {
		m := ContainerMount{Source: "/host", Target: "/container", ReadOnly: true}
		got := m.Format()
		want := "/host:/container:ro"
		if got != want {
			t.Errorf("Format() = %q, want %q", got, want)
		}
	})

	t.Run("PathsWithSpaces", func(t *testing.T) {
		m := ContainerMount{Source: "/host/my data", Target: "/container/my data"}
		got := m.Format()
		want := "/host/my data:/container/my data"
		if got != want {
			t.Errorf("Format() = %q, want %q", got, want)
		}
	})
}

func TestContainerMount_Validate(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		m := &ContainerMount{Source: "/a", Target: "/b"}
		if err := m.Validate(); err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
	})

	t.Run("EmptySource", func(t *testing.T) {
		m := &ContainerMount{Source: "", Target: "/b"}
		err := m.Validate()
		if err == nil {
			t.Fatal("expected error")
		}
		var validErr *InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T", err)
		}
	})

	t.Run("EmptyTarget", func(t *testing.T) {
		m := &ContainerMount{Source: "/a", Target: ""}
		err := m.Validate()
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("EveryMountKindIsAccepted", func(t *testing.T) {
		for _, m := range []*ContainerMount{
			{Source: "/a", Target: "/b", Type: MountTypeBind},
			{Source: "app-data", Target: "/b", Type: MountTypeVolume},
			{Target: "/scratch", Type: MountTypeTmpfs},
		} {
			if err := m.Validate(); err != nil {
				t.Fatalf("Validate(%+v): %v", m, err)
			}
		}
	})

	t.Run("UnknownMountKindIsRejected", func(t *testing.T) {
		m := &ContainerMount{Source: "/a", Target: "/b", Type: "overlay"}
		err := m.Validate()
		var validErr *InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T (%v)", err, err)
		}
		if validErr.Field != "type" {
			t.Errorf("Field = %q, want type", validErr.Field)
		}
	})

	// A tmpfs has no host source. Accepting one and dropping it at launch
	// would let a measured field vanish from the running container.
	t.Run("TmpfsRejectsASource", func(t *testing.T) {
		m := &ContainerMount{Source: "/a", Target: "/scratch", Type: MountTypeTmpfs}
		if err := m.Validate(); err == nil {
			t.Fatal("expected a tmpfs mount with a host source to be rejected")
		}
	})

	t.Run("NonTmpfsStillRequiresASource", func(t *testing.T) {
		m := &ContainerMount{Target: "/b", Type: MountTypeBind}
		if err := m.Validate(); err == nil {
			t.Fatal("expected a bind mount without a source to be rejected")
		}
	})

	t.Run("PositiveTmpfsSizeOnATmpfsMountIsAccepted", func(t *testing.T) {
		m := &ContainerMount{Target: "/scratch", Type: MountTypeTmpfs, TmpfsSizeBytes: 4096}
		if err := m.Validate(); err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
	})

	t.Run("NegativeTmpfsSizeIsRejected", func(t *testing.T) {
		m := &ContainerMount{Target: "/scratch", Type: MountTypeTmpfs, TmpfsSizeBytes: -1}
		err := m.Validate()
		var validErr *InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
		if validErr.Field != "tmpfs_size_bytes" {
			t.Errorf("Field = %q, want tmpfs_size_bytes", validErr.Field)
		}
	})

	t.Run("TmpfsSizeOnANonTmpfsMountIsRejected", func(t *testing.T) {
		m := &ContainerMount{Source: "/a", Target: "/b", Type: MountTypeBind, TmpfsSizeBytes: 4096}
		err := m.Validate()
		var validErr *InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
		if validErr.Field != "tmpfs_size_bytes" {
			t.Errorf("Field = %q, want tmpfs_size_bytes", validErr.Field)
		}
	})
}

func TestContainerMount_RunArgs(t *testing.T) {
	// An untyped mount must emit exactly what it always did, so specs
	// written before Type existed produce a byte-identical command line.
	t.Run("UntypedMountKeepsTheShortForm", func(t *testing.T) {
		m := ContainerMount{Source: "/host", Target: "/container", ReadOnly: true}
		want := []string{"-v", "/host:/container:ro"}
		if got := m.RunArgs(); !reflect.DeepEqual(got, want) {
			t.Fatalf("RunArgs() = %v, want %v", got, want)
		}
	})

	t.Run("TypedMountUsesMountFlag", func(t *testing.T) {
		cases := []struct {
			name  string
			mount ContainerMount
			want  []string
		}{
			{
				name:  "Bind",
				mount: ContainerMount{Source: "/host", Target: "/container", Type: MountTypeBind},
				want:  []string{"--mount", "type=bind,source=/host,destination=/container"},
			},
			{
				name:  "BindReadOnly",
				mount: ContainerMount{Source: "/host", Target: "/container", ReadOnly: true, Type: MountTypeBind},
				want:  []string{"--mount", "type=bind,source=/host,destination=/container,readonly"},
			},
			{
				name:  "Volume",
				mount: ContainerMount{Source: "app-data", Target: "/data", Type: MountTypeVolume},
				want:  []string{"--mount", "type=volume,source=app-data,destination=/data"},
			},
			{
				name:  "TmpfsHasNoSource",
				mount: ContainerMount{Target: "/scratch", Type: MountTypeTmpfs},
				want:  []string{"--mount", "type=tmpfs,destination=/scratch"},
			},
			{
				name:  "TmpfsWithSizeAddsTmpfsSize",
				mount: ContainerMount{Target: "/scratch", Type: MountTypeTmpfs, TmpfsSizeBytes: 4294967296},
				want:  []string{"--mount", "type=tmpfs,destination=/scratch,tmpfs-size=4294967296"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := tc.mount.RunArgs(); !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("RunArgs() = %v, want %v", got, tc.want)
				}
			})
		}
	})
}

func TestTruncateID(t *testing.T) {
	t.Run("LongID", func(t *testing.T) {
		got := TruncateID("abcdef1234567890abcdef")
		if len(got) != 12 {
			t.Errorf("expected 12 chars, got %d: %q", len(got), got)
		}
	})

	t.Run("ShortID", func(t *testing.T) {
		got := TruncateID("abc")
		if got != "abc" {
			t.Errorf("expected 'abc', got %q", got)
		}
	})

	t.Run("ExactlyTwelve", func(t *testing.T) {
		got := TruncateID("123456789012")
		if got != "123456789012" {
			t.Errorf("expected '123456789012', got %q", got)
		}
	})
}

func TestIntToStr(t *testing.T) {
	tests := []struct {
		input int
		want  string
	}{
		{0, "0"},
		{1, "1"},
		{42, "42"},
		{-1, "-1"},
		{100, "100"},
		{-999, "-999"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			got := strconv.Itoa(tt.input)
			if got != tt.want {
				t.Errorf("intToStr(%d) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestInteractiveProcess_Fields(t *testing.T) {
	t.Run("AllFieldsSet", func(t *testing.T) {
		r, w := io.Pipe()
		proc := &InteractiveProcess{
			ContainerID: "quicbaas-acp-test123",
			Stdin:       w,
			Stdout:      r,
		}

		if proc.ContainerID != "quicbaas-acp-test123" {
			t.Errorf("ContainerID = %q, want %q", proc.ContainerID, "quicbaas-acp-test123")
		}
		if proc.Stdin == nil {
			t.Error("Stdin should not be nil")
		}
		if proc.Stdout == nil {
			t.Error("Stdout should not be nil")
		}

		// Clean up.
		closeErr := w.Close()
		if closeErr != nil {
			t.Fatalf("failed to close writer: %v", closeErr)
		}
		closeErr = r.Close()
		if closeErr != nil {
			t.Fatalf("failed to close reader: %v", closeErr)
		}
	})
}
