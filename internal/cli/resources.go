package cli

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"

	"github.com/airboxhq/airbox-go"
	"github.com/spf13/cobra"
)

func (a *app) templatesCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "templates", Short: "Your approved WhatsApp templates"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the approved templates with their placeholders",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			templates, err := client.Templates.List(a.context(cmd))
			if err != nil {
				return err
			}

			rows := [][]string{}
			for _, template := range templates {
				rows = append(rows, []string{template.Name, template.Language, template.Category, shorten(template.Body, 60)})
			}

			return a.table(map[string]any{"data": templates}, []string{"NAME", "LANGUAGE", "CATEGORY", "BODY"}, rows)
		},
	})

	return cmd
}

func (a *app) channelsCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "channels", Short: "Your WhatsApp and Instagram channels"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the channels with their status, limits and health",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			channels, err := client.Channels.List(a.context(cmd))
			if err != nil {
				return err
			}

			rows := [][]string{}
			for _, channel := range channels {
				rows = append(rows, []string{channel.Channel, channel.Status, channel.SendsTo, value(channel.Quality)})
			}

			return a.table(map[string]any{"data": channels}, []string{"CHANNEL", "STATUS", "SENDS TO", "QUALITY"}, rows)
		},
	})

	return cmd
}

func (a *app) mediaCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "media", Short: "Upload a file to send by its id, or download one"}
	cmd.AddCommand(a.uploadCommand(), a.downloadCommand())

	return cmd
}

func (a *app) uploadCommand() *cobra.Command {
	var params airbox.UploadParams
	cmd := &cobra.Command{
		Use:     "upload <file>",
		Short:   "Upload a file, then send it with its id",
		Example: "  id=$(airbox media upload invoice.pdf | jq -r .id)\n  airbox messages send --to +77011234567 --document \"$id\" --filename invoice.pdf",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			file, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer file.Close()

			params.Filename = filepath.Base(args[0])
			if params.ContentType == "" {
				params.ContentType = contentType(file)
			}
			client, err := a.client()
			if err != nil {
				return err
			}
			media, err := client.Media.Upload(a.context(cmd), file, params)
			if err != nil {
				return err
			}

			return a.print(media)
		},
	}
	cmd.Flags().StringVar(&params.Channel, "channel", "", "whatsapp or instagram (default whatsapp)")
	cmd.Flags().StringVar(&params.ContentType, "type", "", "the file's MIME type (default from its name or its first bytes)")

	return cmd
}

// contentType names the file's type from its extension, or else from its first bytes.
func contentType(file *os.File) string {
	if known := mime.TypeByExtension(filepath.Ext(file.Name())); known != "" {
		return known
	}
	head := make([]byte, 512)
	read, _ := file.Read(head)
	_, _ = file.Seek(0, io.SeekStart)

	return http.DetectContentType(head[:read])
}

func (a *app) downloadCommand() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "download <id>",
		Short: "Download a file a customer sent, or one you uploaded",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if output == "" && a.tty {
				return errors.New("say where to save it: -o <file>, or -o - for standard output")
			}
			client, err := a.client()
			if err != nil {
				return err
			}
			data, err := client.Media.Download(a.context(cmd), args[0])
			if err != nil {
				return err
			}

			if output == "" || output == "-" {
				_, err = a.stdout.Write(data)
				return err
			}
			if err := os.WriteFile(output, data, 0o644); err != nil {
				return err
			}
			fmt.Fprintf(a.stderr, "Saved %d bytes to %s\n", len(data), output)

			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "the file to save it to, - for standard output")

	return cmd
}

func (a *app) simulateCommand() *cobra.Command {
	var params airbox.InboundParams
	cmd := &cobra.Command{
		Use:   "simulate",
		Short: "Write to your workspace as a customer, with a test key",
		Long: `Writes a message to your workspace as if a customer sent it, through the simulator.
It arrives like a real one: in the conversation and as a message.received webhook.
Only a test key may call it.`,
		Example: `  airbox simulate --from +77011234567 --text "Hello! Is my order ready?"`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if params.From == "" || params.Text == "" {
				return errors.New("--from and --text are required")
			}
			client, err := a.client()
			if err != nil {
				return err
			}
			message, err := client.Test.Inbound(a.context(cmd), params)
			if err != nil {
				return err
			}

			return a.print(message)
		},
	}
	cmd.Flags().StringVar(&params.From, "from", "", "the customer's phone in E.164, or a WhatsApp user_id such as KZ.13491208655302741918 for one with no number")
	cmd.Flags().StringVar(&params.Text, "text", "", "what the customer writes")
	cmd.Flags().StringVar(&params.Name, "name", "", "the customer's name")

	return cmd
}
