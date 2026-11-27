package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"provisioner-ubuntu/internal/provconfig"
	"provisioner-ubuntu/internal/vmtest"
)

// verifyDiskCmd asserts that an installed qcow2 (the output of `test-vm`)
// actually contains a successful autoinstall: correct partition layout plus
// the files the installer and late-commands must have produced. This closes
// the loop after a VM run — `test-vm` itself only reports disk growth and
// console output, while this command makes the verdict explicit.
func verifyDiskCmd() *cobra.Command {
	var disk, configFile string
	cmd := &cobra.Command{
		Use:   "verify-disk",
		Short: "Assert an installed qcow2 (test-vm output) is a successful autoinstall",
		RunE: func(cmd *cobra.Command, args []string) error {
			pc, err := provconfig.Load(configFile)
			if err != nil {
				return err
			}
			if pc.Identity.Username == "" {
				return fmt.Errorf("config: identity.username is required")
			}
			if pc.Identity.Hostname == "" {
				return fmt.Errorf("config: identity.hostname is required")
			}
			v, err := vmtest.OpenVerifier(disk)
			if err != nil {
				return err
			}
			defer v.Close()
			if err := vmtest.AssertInstall(v, vmtest.InstallChecks{
				Hostname: pc.Identity.Hostname,
				User:     pc.Identity.Username,
			}); err != nil {
				return fmt.Errorf("install not verified: %w", err)
			}
			fmt.Printf("install verified: %s is a successful autoinstall\n", disk)
			return nil
		},
	}
	cmd.Flags().StringVar(&disk, "disk", "", "installed qcow2 to verify (required)")
	cmd.Flags().StringVar(&configFile, "config", "", "provisioner config file path (default: config/provisioner.yaml)")
	_ = cmd.MarkFlagRequired("disk")
	return cmd
}
