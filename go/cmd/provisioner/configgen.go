package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"provisioner-ubuntu/internal/autoinstall"
	"provisioner-ubuntu/internal/provconfig"
)

func configgenCmd() *cobra.Command {
	var serial, user, passHash, configFile string
	cmd := &cobra.Command{
		Use:   "config-gen",
		Short: "Render user-data + grub.cfg from the typed config",
		Long: "Render the autoinstall seed artifacts exactly as `usb` would build\n" +
			"them. Values come from config/provisioner.yaml, overridden by flags.",
		RunE: func(cmd *cobra.Command, args []string) error {
			// Same loader and same override order as the usb command, so what
			// this prints is what actually gets written to the seed.
			pc, err := provconfig.Load(configFile)
			if err != nil {
				return err
			}

			c := autoinstall.Default()
			if err := c.ApplyProvConfig(pc); err != nil {
				return err
			}

			// Flags win over the config file.
			if serial != "" {
				c.DiskSerial = serial
			}
			if user != "" {
				c.Identity.Username = user
			}
			if passHash != "" {
				c.Identity.PasswordHash = passHash
			}

			ud, err := autoinstall.RenderUserData(c)
			if err != nil {
				return err
			}
			fmt.Println("=== user-data ===")
			fmt.Print(ud)
			fmt.Println("=== grub.cfg ===")
			fmt.Print(autoinstall.RenderGrubCfg("/cdrom/nocloud/", true))
			return nil
		},
	}
	cmd.Flags().StringVar(&serial, "serial", "", "target disk serial (default from config)")
	cmd.Flags().StringVar(&user, "user", "", "created user (default from config)")
	cmd.Flags().StringVar(&passHash, "pass-hash", "", "sha512-crypt password hash, bypassing the config password")
	cmd.Flags().StringVar(&configFile, "config", "", "provisioner config file path (default: config/provisioner.yaml)")
	return cmd
}
