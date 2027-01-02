package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/settings"
)

// The detached composer has to offer the same spellcheck settings as the main
// window, and a word added there has to reach the shared user dictionary.
func TestDetachedComposerSpellcheckSettings(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	main := &App{settingsStore: settings.NewStore(db)}
	composer := &ComposerApp{settingsStore: settings.NewStore(db)}

	if err := main.SetSpellcheckLanguages([]string{"de"}); err != nil {
		t.Fatalf("SetSpellcheckLanguages: %v", err)
	}
	if err := main.SetSpellcheckEnabled(false); err != nil {
		t.Fatalf("SetSpellcheckEnabled: %v", err)
	}
	if err := main.SetLanguage("de"); err != nil {
		t.Fatalf("SetLanguage: %v", err)
	}

	if langs, err := composer.GetSpellcheckLanguages(); err != nil || !slices.Equal(langs, []string{"de"}) {
		t.Errorf("GetSpellcheckLanguages = %v, %v, want [de]", langs, err)
	}
	if enabled, err := composer.GetSpellcheckEnabled(); err != nil || enabled {
		t.Errorf("GetSpellcheckEnabled = %v, %v, want false", enabled, err)
	}
	if lang, err := composer.GetLanguage(); err != nil || lang != "de" {
		t.Errorf("GetLanguage = %q, %v, want de", lang, err)
	}

	if err := composer.AddSpellcheckCustomWord("Zollernalb"); err != nil {
		t.Fatalf("AddSpellcheckCustomWord: %v", err)
	}
	for name, get := range map[string]func() ([]string, error){
		"main":     main.GetSpellcheckCustomWords,
		"composer": composer.GetSpellcheckCustomWords,
	} {
		if words, err := get(); err != nil || !slices.Equal(words, []string{"Zollernalb"}) {
			t.Errorf("%s: GetSpellcheckCustomWords = %v, %v, want [Zollernalb]", name, words, err)
		}
	}
}
