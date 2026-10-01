// Package api contains the narrow interface of the conjur-api-go client used by the provider.
package api

import (
	"io"

	"github.com/cyberark/conjur-api-go/conjurapi"
)

// Fails to compile if conjurapi.ClientV2 stops satisfying the interface, e.g. after a conjur-api-go upgrade.
var _ ClientV2 = (*conjurapi.ClientV2)(nil)

// ClientV2 lists only the methods of conjurapi.ClientV2 that the provider uses. It exists so the client can be replaced with a mock in unit tests.
// To use another method of conjurapi.ClientV2, add it here with the same signature and regenerate the mock (see CONTRIBUTING.md).
type ClientV2 interface {
	AddGroupMember(string, conjurapi.GroupMember) (*conjurapi.GroupMember, error)
	AddSecret(string, string) error
	BatchRetrieveSecrets([]string) (*conjurapi.BatchSecretResponse, error)
	CertificateIssue(string, conjurapi.Issue) (*conjurapi.CertificateResponse, error)
	CertificateSign(string, conjurapi.Sign) (*conjurapi.CertificateResponse, error)
	CheckPermissionForRole(string, string, string) (bool, error)
	CreateAuthenticator(*conjurapi.AuthenticatorBase) (*conjurapi.AuthenticatorResponse, error)
	CreateBranch(conjurapi.Branch) (*conjurapi.Branch, error)
	CreateGroup(conjurapi.Group) (*conjurapi.Group, error)
	CreateIssuer(conjurapi.Issuer) (conjurapi.Issuer, error)
	CreateSafe(conjurapi.Safe) (*conjurapi.Safe, error)
	CreateStaticSecret(conjurapi.StaticSecret) (*conjurapi.StaticSecretResponse, error)
	CreateWorkload(conjurapi.Workload) ([]byte, error)
	DeleteAuthenticator(string, string) error
	DeleteBranch(string) error
	DeleteGroup(string) error
	DeleteGroupAnnotation(string, string) error
	DeleteIssuer(string, bool) error
	DeleteSafe(string, string) error
	DeleteWorkload(string) ([]byte, error)
	EnableAuthenticator(string, string, bool) error
	GetAuthenticator(string, string) (*conjurapi.AuthenticatorResponse, error)
	GetConfig() conjurapi.Config
	GetSafe(string, string) (*conjurapi.Safe, error)
	GetStaticSecretDetails(string) (*conjurapi.StaticSecretResponse, error)
	Issuer(string) (conjurapi.Issuer, error)
	LoadPolicy(conjurapi.PolicyMode, string, io.Reader) (*conjurapi.PolicyResponse, error)
	ReadBranch(string) (*conjurapi.Branch, error)
	ReadGroup(string) (*conjurapi.Group, error)
	RemoveGroupMember(string, conjurapi.GroupMember) ([]byte, error)
	ReplaceSafe(conjurapi.Safe) (*conjurapi.Safe, error)
	RetrieveSecret(string) ([]byte, error)
	RetrieveSecretWithVersion(string, int) ([]byte, error)
	RoleExists(string) (bool, error)
	RoleMemberships(string) ([]map[string]any, error)
	UpdateGroup(conjurapi.Group) (*conjurapi.Group, error)
	UpdateIssuer(string, conjurapi.IssuerUpdate) (conjurapi.Issuer, error)
	UpdateWorkload(string, conjurapi.WorkloadFields) (*conjurapi.Workload, error)
}
