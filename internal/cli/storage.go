package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Mostafaa021/chaos-service/internal/storage"
)

func newStorageCmd(g *globalFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "storage", Short: "Prepare the database for chaosctl"}
	var printSQL bool
	var provider string
	setup := &cobra.Command{
		Use:   "setup",
		Short: "Create or update the tables (an administrator runs it once per version)",
		Long: `Creates the tables of chaosctl, or updates them to this version. Data stays.

Every chaosctl does the same when it starts, if its login may create tables. Use
this command if it may not: run it once with a login that may, before the first
start and before each new version. The login of chaosctl itself then only needs
to read and write rows.

With --print-sql it prints the SQL instead, for administrators who run it
themselves. That needs no connection to the database.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !printSQL {
				if provider != "" {
					return exitf(3, "--provider only goes with --print-sql; otherwise the config file names the storage")
				}
				return withStore(g, func(_ context.Context, store storage.Store) error {
					fmt.Fprintf(cmd.OutOrStdout(), "ready for this version: %s\n", store.Describe())
					return nil
				})
			}
			cfg, err := loadConfigOptional(g)
			if err != nil {
				return exitf(3, "%v", err)
			}
			var sc storage.Config
			if cfg != nil {
				sc = cfg.Storage
			}
			if provider != "" && provider != sc.Provider { // else the file's options count, such as the schema
				sc = storage.Config{Provider: provider}
			}
			script, err := storage.SetupScript(sc)
			if err != nil {
				return exitf(3, "%v", err)
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), script)
			return err
		},
	}
	setup.Flags().BoolVar(&printSQL, "print-sql", false, "print the SQL instead of running it")
	setup.Flags().StringVar(&provider, "provider", "", "with --print-sql: the storage, such as sqlserver, if there is no config file")
	cmd.AddCommand(setup)
	return cmd
}
