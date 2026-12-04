package web

import (
	"io/fs"
	"testing"

	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/pelletier/go-toml/v2"
	"golang.org/x/text/language"
)

func TestBundledAdminTranslations(t *testing.T) {
	bundle := i18n.NewBundle(language.English)
	bundle.RegisterUnmarshalFunc("toml", toml.Unmarshal)
	err := fs.WalkDir(i18nFS, "translation", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := i18nFS.ReadFile(path)
		if err != nil {
			return err
		}
		_, err = bundle.ParseMessageFileBytes(data, path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, locale := range []string{"en-US", "fa-IR"} {
		localizer := i18n.NewLocalizer(bundle, locale)
		for _, key := range []string{"title", "periodInfo", "passwordHint", "create", "superuser", "currentClients", "periodClients", "periodBytes", "periodStart", "editPassword", "reset", "resetConfirm", "owner"} {
			if _, err := localizer.Localize(&i18n.LocalizeConfig{MessageID: "admins." + key}); err != nil {
				t.Errorf("%s %s: %v", locale, key, err)
			}
		}
	}
}
