package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/airboxhq/airbox-go"
	"github.com/spf13/cobra"
)

func (a *app) messagesCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "messages", Short: "Send a message, or read one back with its status"}
	cmd.AddCommand(a.sendCommand(), a.getMessageCommand())

	return cmd
}

type sendFlags struct {
	to, channel, text, image, video, audio, voice, document, template, language, caption, filename, data, key string
	params                                                                                                    []string
}

func (a *app) sendCommand() *cobra.Command {
	var f sendFlags
	cmd := &cobra.Command{
		Use:   "send",
		Short: "Send a message on WhatsApp or Instagram",
		Long: `Sends one message. Pick what to send with one of --text, --image, --video, --audio,
--voice, --document or --template. A media flag takes a public link or an uploaded
file's id from airbox media upload.

--data takes the whole body as JSON, for buttons, lists and locations: inline,
@file or - for standard input. --to and --channel override what it says.`,
		Example: `  airbox messages send --to +77011234567 --text "Your order is ready"
  airbox messages send --to KZ.13491208655302741918 --text "Thanks, we got it"
  airbox messages send --to +77011234567 --template order_ready --language en --param 1042
  airbox messages send --to +77011234567 --document https://example.com/invoice.pdf --filename invoice.pdf
  airbox messages send --data @buttons.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			message, err := f.message(a.stdin)
			if err != nil {
				return err
			}
			client, err := a.client()
			if err != nil {
				return err
			}

			options := []airbox.RequestOption{}
			if f.key != "" {
				options = append(options, airbox.WithIdempotencyKey(f.key))
			}
			data, err := client.Messages.Send(a.context(cmd), message, options...)
			if err != nil {
				return err
			}

			return a.print(data)
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&f.to, "to", "", "a phone in E.164, such as +77011234567, a WhatsApp customer's user_id, such as KZ.13491208655302741918, or an Instagram customer's from")
	flags.StringVar(&f.channel, "channel", "", "whatsapp, instagram or auto (default auto, whatsapp for a template)")
	flags.StringVar(&f.text, "text", "", "a text message")
	flags.StringVar(&f.image, "image", "", "an image: a link or a media id")
	flags.StringVar(&f.video, "video", "", "a video: a link or a media id")
	flags.StringVar(&f.audio, "audio", "", "an audio file: a link or a media id")
	flags.StringVar(&f.voice, "voice", "", "a voice message: a link or a media id")
	flags.StringVar(&f.document, "document", "", "a document: a link or a media id")
	flags.StringVar(&f.template, "template", "", "an approved template's name")
	flags.StringVar(&f.language, "language", "", "the template's language, such as en or ru")
	flags.StringArrayVar(&f.params, "param", nil, "a value for the template's next placeholder, repeat in order")
	flags.StringVar(&f.caption, "caption", "", "a caption for an image, a video or a document")
	flags.StringVar(&f.filename, "filename", "", "the name the customer sees on a document")
	flags.StringVar(&f.data, "data", "", "the whole message as JSON: inline, @file or -")
	flags.StringVar(&f.key, "idempotency-key", "", "send at most once for this key")

	return cmd
}

// message builds the body from the flags, on top of --data when it is given.
func (f sendFlags) message(stdin io.Reader) (*airbox.SendMessageParams, error) {
	message := &airbox.SendMessageParams{}
	if f.data != "" {
		raw, err := readData(f.data, stdin)
		if err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(message); err != nil {
			return nil, fmt.Errorf("--data is not a message body: %w", err)
		}
	}
	if f.to != "" {
		message.To = f.to
	}
	if f.channel != "" {
		message.Channel = f.channel
	}

	kinds := []string{}
	pick := func(kind string) {
		kinds = append(kinds, "--"+kind)
		message.Type = kind
	}
	if f.text != "" {
		pick("text")
		message.Text = &airbox.Text{Body: f.text}
	}
	if f.image != "" {
		pick("image")
		link, id := source(f.image)
		message.Image = &airbox.Image{URL: link, MediaID: id, Caption: f.caption}
	}
	if f.video != "" {
		pick("video")
		link, id := source(f.video)
		message.Video = &airbox.Image{URL: link, MediaID: id, Caption: f.caption}
	}
	if f.audio != "" {
		pick("audio")
		link, id := source(f.audio)
		message.Audio = &airbox.Voice{URL: link, MediaID: id}
	}
	if f.voice != "" {
		pick("voice")
		link, id := source(f.voice)
		message.Voice = &airbox.Voice{URL: link, MediaID: id}
	}
	if f.document != "" {
		pick("document")
		link, id := source(f.document)
		message.Document = &airbox.Document{URL: link, MediaID: id, Filename: f.filename, Caption: f.caption}
	}
	if f.template != "" {
		pick("template")
		if f.language == "" {
			return nil, errors.New("--template needs --language, such as en or ru")
		}
		message.Template = &airbox.Template{Name: f.template, Language: f.language, Parameters: f.params}
		if message.Channel == "" {
			message.Channel = "whatsapp"
		}
	}

	switch {
	case len(kinds) > 1:
		return nil, fmt.Errorf("send one thing at a time, not %s", strings.Join(kinds, " and "))
	case len(kinds) == 0 && f.data == "":
		return nil, errors.New("say what to send: --text, --image, --video, --audio, --voice, --document, --template or --data")
	case message.To == "":
		return nil, errors.New("--to is required: a phone in E.164, such as +77011234567, or a WhatsApp user_id")
	}
	if message.Channel == "" {
		message.Channel = "auto"
	}

	return message, nil
}

// source splits a media flag into a link or an uploaded file's id.
func source(media string) (link, id string) {
	if strings.HasPrefix(media, "https://") || strings.HasPrefix(media, "http://") {
		return media, ""
	}

	return "", media
}

// readData reads JSON given inline, as @file or as - for standard input.
func readData(data string, stdin io.Reader) ([]byte, error) {
	switch {
	case data == "-":
		return io.ReadAll(stdin)
	case strings.HasPrefix(data, "@"):
		return os.ReadFile(strings.TrimPrefix(data, "@"))
	}

	return []byte(data), nil
}

func (a *app) getMessageCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "A message by id, with its status and the reason if it did not go",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			data, err := client.Messages.Get(a.context(cmd), args[0])
			if err != nil {
				return err
			}

			return a.print(data)
		},
	}
}
