package app

import "testing"

func TestResolveRolePolicy(t *testing.T) {
	cases := []struct {
		name             string
		in               RoleInput
		wantRole         IndexRole
		wantAutoBuild    bool
		wantReadyClient  bool
		wantSuppressDeny bool
	}{
		{
			name:             "local owner default builds when manifest missing",
			in:               RoleInput{SharedGroup: false, Manual: false, HasManifest: false},
			wantRole:         RoleLocalOwner,
			wantAutoBuild:    true,
			wantReadyClient:  false,
			wantSuppressDeny: false,
		},
		{
			name:             "local owner with manifest does not auto build",
			in:               RoleInput{SharedGroup: false, Manual: false, HasManifest: true, IndexState: "ok"},
			wantRole:         RoleLocalOwner,
			wantAutoBuild:    false,
			wantReadyClient:  false,
			wantSuppressDeny: false,
		},
		{
			name:             "local owner manual mode does not auto build",
			in:               RoleInput{SharedGroup: false, Manual: true, HasManifest: false},
			wantRole:         RoleLocalOwner,
			wantAutoBuild:    false,
			wantReadyClient:  false,
			wantSuppressDeny: false,
		},
		{
			name:             "shared index client ready when state ok",
			in:               RoleInput{SharedGroup: true, Manual: true, HasManifest: true, IndexState: "ok"},
			wantRole:         RoleSharedClient,
			wantAutoBuild:    false,
			wantReadyClient:  true,
			wantSuppressDeny: true,
		},
		{
			name:             "shared index client missing not ready",
			in:               RoleInput{SharedGroup: true, Manual: true, HasManifest: false, IndexState: "missing"},
			wantRole:         RoleSharedClient,
			wantAutoBuild:    false,
			wantReadyClient:  false,
			wantSuppressDeny: true,
		},
		{
			name:             "shared index client corrupt not ready",
			in:               RoleInput{SharedGroup: true, Manual: true, HasManifest: true, IndexState: "corrupt"},
			wantRole:         RoleSharedClient,
			wantAutoBuild:    false,
			wantReadyClient:  false,
			wantSuppressDeny: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pol := ResolveRolePolicy(tc.in)
			if got := pol.Role(); got != tc.wantRole {
				t.Errorf("Role() = %v, want %v", got, tc.wantRole)
			}
			if got := pol.AutoBuildOnInstall(); got != tc.wantAutoBuild {
				t.Errorf("AutoBuildOnInstall() = %v, want %v", got, tc.wantAutoBuild)
			}
			if got := pol.ReadyClient(); got != tc.wantReadyClient {
				t.Errorf("ReadyClient() = %v, want %v", got, tc.wantReadyClient)
			}
			if got := pol.SuppressStoreDenied(); got != tc.wantSuppressDeny {
				t.Errorf("SuppressStoreDenied() = %v, want %v", got, tc.wantSuppressDeny)
			}
		})
	}
}
