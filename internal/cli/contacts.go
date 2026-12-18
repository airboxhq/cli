package cli

import (
	"strconv"

	"github.com/airboxhq/airbox-go"
	"github.com/spf13/cobra"
)

func (a *app) contactsCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "contacts", Short: "Your contacts, their conversations and their consent"}
	cmd.AddCommand(a.listContactsCommand(), a.getContactCommand(), a.conversationCommand(), a.consentCommand())

	return cmd
}

func (a *app) listContactsCommand() *cobra.Command {
	var params airbox.ListContactsParams
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List contacts, newest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			page, err := client.Contacts.List(a.context(cmd), params)
			if err != nil {
				return err
			}

			rows := [][]string{}
			for _, contact := range page.Data {
				rows = append(rows, []string{contact.ID, contact.Name, value(contact.Phone), value(contact.UserID), value(contact.Channel), strconv.FormatBool(contact.Consent)})
			}
			if err := a.table(page, []string{"ID", "NAME", "PHONE", "USER ID", "CHANNEL", "CONSENT"}, rows); err != nil {
				return err
			}
			if page.HasMore && len(page.Data) > 0 {
				a.note("More: airbox contacts list --after %s", page.Data[len(page.Data)-1].ID)
			}

			return nil
		},
	}
	cmd.Flags().StringVar(&params.Phone, "phone", "", "only the contact with this phone, in E.164")
	cmd.Flags().IntVar(&params.Limit, "limit", 0, "how many, 1 to 100 (default 20)")
	cmd.Flags().StringVar(&params.After, "after", "", "the last contact's id on the previous page")

	return cmd
}

func (a *app) getContactCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "A contact, with the time its free-text window ends",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			contact, err := client.Contacts.Get(a.context(cmd), args[0])
			if err != nil {
				return err
			}

			return a.print(contact)
		},
	}
}

func (a *app) conversationCommand() *cobra.Command {
	var params airbox.ListMessagesParams
	cmd := &cobra.Command{
		Use:   "messages <id>",
		Short: "A contact's conversation, newest first, in both directions",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			page, err := client.Contacts.ListMessages(a.context(cmd), args[0], params)
			if err != nil {
				return err
			}

			rows := [][]string{}
			for _, message := range page.Data {
				at, text := message.CreatedAt, ""
				if message.Direction == "inbound" {
					at = message.ReceivedAt
				}
				if message.Text != nil {
					text = shorten(message.Text.Body, 60)
				}
				rows = append(rows, []string{at, message.Direction, message.Type, message.Status, text})
			}
			if err := a.table(page, []string{"TIME", "DIRECTION", "TYPE", "STATUS", "TEXT"}, rows); err != nil {
				return err
			}
			if page.HasMore && len(page.Data) > 0 {
				a.note("Older: airbox contacts messages %s --after %s", args[0], page.Data[len(page.Data)-1].ID)
			}

			return nil
		},
	}
	cmd.Flags().IntVar(&params.Limit, "limit", 0, "how many, 1 to 100 (default 20)")
	cmd.Flags().StringVar(&params.After, "after", "", "the last message's id on the previous page")

	return cmd
}

func (a *app) consentCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "consent", Short: "Record that a customer agreed to be written to, or withdrew it"}
	for _, grant := range []bool{true, false} {
		use, short := "grant <phone>", "Record a customer's consent"
		if !grant {
			use, short = "withdraw <phone>", "Record that a customer withdrew their consent"
		}
		cmd.AddCommand(&cobra.Command{
			Use:   use,
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				client, err := a.client()
				if err != nil {
					return err
				}
				consent := client.Contacts.WithdrawConsent
				if grant {
					consent = client.Contacts.GrantConsent
				}
				recorded, err := consent(a.context(cmd), args[0])
				if err != nil {
					return err
				}

				return a.print(recorded)
			},
		})
	}

	return cmd
}
