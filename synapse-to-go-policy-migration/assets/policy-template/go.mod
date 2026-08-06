// Rename the module to match where the policy actually lives.
// Local policies referenced by filePath in build.yaml are not resolved through
// Go modules, so the path only needs to be internally consistent.
module github.com/acme/policies/my-policy

go 1.26.2

// Check for a newer sdk/core release before pinning this.
require github.com/wso2/api-platform/sdk/core v0.2.15
