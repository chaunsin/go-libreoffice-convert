// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"fmt"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// Official service names and the product configuration node used for runtime
// information (officecfg/registry/schema/org/openoffice/Setup.xcs).
const (
	configProviderService      = "com.sun.star.configuration.ConfigurationProvider"
	configurationAccessService = "com.sun.star.configuration.ConfigurationAccess"
	productNode                = "/org.openoffice.Setup/Product"
)

// ConfigNode opens a read-only view of a LibreOffice configuration node.
// It follows the official ConfigurationProvider -> ConfigurationAccess route
// used by filter/source/pdf/pdfexport.cxx. The caller can use XNameAccess
// methods on the returned object to inspect individual values and must
// Release it when done.
func (s *Session) ConfigNode(ctx context.Context, path string) (*Object, error) {
	if path == "" {
		return nil, errors.New("uno: empty configuration node path")
	}

	provider, err := s.Service(ctx, configProviderService, XMultiServiceFactory)
	if err != nil {
		return nil, fmt.Errorf("uno: create configuration provider: %w", err)
	}

	defer func() { _ = provider.Release() }()

	ret, _, err := provider.Call(
		ctx,
		CreateInstanceWithArguments,
		configurationAccessService,
		[]any{NamedValueOf("nodepath", unotype.Any{Type: unotype.TypeString, Value: path})},
	)
	if err != nil {
		return nil, fmt.Errorf("uno: open configuration node %q: %w", path, err)
	}

	ref, ok := ret.(unotype.Interface)
	if !ok || ref.OID == "" {
		return nil, fmt.Errorf("uno: configuration node %q returned %T, want an interface", path, ret)
	}

	node := s.track(&Object{session: s, oid: ref.OID, iface: XInterface})
	// The XInterface reference is single-use: the returned XNameAccess owns
	// its own acquire, so this one must not stay tracked (M1).
	defer func() { _ = node.Release() }()

	access, err := node.QueryInterface(ctx, XNameAccess)
	if err != nil {
		return nil, fmt.Errorf("uno: query configuration node %q: %w", path, err)
	}
	return access, nil
}

// ConfigNode opens a read-only view of a LibreOffice configuration node.
func ConfigNode(ctx context.Context, s *Session, path string) (*Object, error) {
	if s == nil {
		return nil, errors.New("uno: nil session")
	}
	return s.ConfigNode(ctx, path)
}

func readRuntimeInfo(ctx context.Context, s *Session) (RuntimeInfo, error) {
	node, err := s.ConfigNode(ctx, productNode)
	if err != nil {
		return RuntimeInfo{}, err
	}

	defer func() { _ = node.Release() }()

	product, err := readConfigString(ctx, node, "ooName")
	if err != nil {
		return RuntimeInfo{}, err
	}

	version, err := readConfigString(ctx, node, "ooSetupVersionAboutBox")
	if err != nil {
		return RuntimeInfo{}, err
	}

	if product == "" || version == "" {
		return RuntimeInfo{}, errors.New("uno: product name and version must not be empty")
	}

	// The official BuildID comes from the Runtime installation's version.ini /
	// versionrc, not from a stable remote UNO property. Leave it unknown rather
	// than reading a potentially different client-local LibreOffice install.
	// Platform follows the same M2 decision: the officecfg Setup schema
	// (/org.openoffice.Setup/Product) declares no stable platform/OS property,
	// so it stays empty instead of guessing from the client's own OS (PRD H8).
	return RuntimeInfo{ProductName: product, Version: version}, nil
}

func readConfigString(ctx context.Context, node *Object, name string) (string, error) {
	ret, _, err := node.Call(ctx, GetByName, name)
	if err != nil {
		return "", fmt.Errorf("uno: read configuration property %q: %w", name, err)
	}

	value, ok := ret.(unotype.Any)
	if !ok {
		return "", fmt.Errorf("uno: configuration property %q is %T, want any", name, ret)
	}

	text, ok := value.Value.(string)
	if !ok {
		return "", fmt.Errorf("uno: configuration property %q contains %T, want string", name, value.Value)
	}
	return text, nil
}
