// Package aws is ferrybox's AWS support (plan 5b). It drives the AWS CLI v2
// rather than an AWS SDK, so profiles keep working in aws, Terraform and
// kubectl, and it never copies tokens out of the CLI's cache.
//
// This part reads and edits ~/.aws/config and ~/.aws/credentials (Load,
// File.Set/Unset/AddSection/RemoveSection, Diff, Config.Save), lists
// profiles (Config.Profiles), finds the tools (DetectTools) and keeps the
// files in memory for the daemon (Watcher).
package aws
