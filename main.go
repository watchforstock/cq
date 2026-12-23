package cq

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/spf13/cobra"
)

// RunMain starts the CQ executable. Kept in the library package so tests can
// import cq while cmd/cq provides the binary entry point.
func RunMain() {
	if err := newRootCommand().Execute(); err != nil {
		log.Fatal(err)
	}
}

func newRootCommand() *cobra.Command {
	dataDir := defaultDataDir()
	root := &cobra.Command{
		Use:           "cq",
		Short:         "CQ graph store",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			return runMainWithDataDir(dataDir)
		},
	}
	root.PersistentFlags().StringVar(&dataDir, "data-dir", dataDir, "Pebble/Bleve data directory")
	root.AddCommand(newImportCommand(&dataDir))
	return root
}

func newImportCommand(dataDir *string) *cobra.Command {
	return &cobra.Command{
		Use:   "import <file.json>",
		Short: "Import graph data from a JSON file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runImportCommand(*dataDir, args[0], cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
}

func runMainWithDataDir(dataDir string) (resultErr error) {
	store, err := NewStore(dataDir)
	if err != nil {
		return err
	}
	defer func() {
		resultErr = errors.Join(resultErr, store.Close())
	}()
	return Run("", store)
}

func runImportCommand(dataDir, path string, stdout, stderr io.Writer) error {
	store, err := NewStore(dataDir)
	if err != nil {
		return err
	}
	started := time.Now()
	summary, importErr := store.ImportJSONFile(path)
	elapsed := time.Since(started)
	closeErr := store.Close()
	if importErr != nil {
		_, progressErr := fmt.Fprintf(stderr, "Import progress: %d ontology types, %d nodes, %d edges in %s\n",
			summary.OntologyTypes, summary.Nodes, summary.Edges, elapsed)
		return errors.Join(importErr, closeErr, progressErr)
	}
	if closeErr != nil {
		return closeErr
	}
	_, writeErr := fmt.Fprintf(stdout, "Imported %d ontology types, %d nodes, %d edges in %s\n",
		summary.OntologyTypes, summary.Nodes, summary.Edges, elapsed)
	return writeErr
}

func defaultDataDir() string {
	if dataDir := os.Getenv("CQ_DATA_DIR"); dataDir != "" {
		return dataDir
	}
	return "cq-data"
}
