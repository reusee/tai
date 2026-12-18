package changes

import (
	"strings"
	"testing"

	"github.com/reusee/tai/blocks"
)

func TestChangeBlockPromptsUseUncommonChineseDelimiter(t *testing.T) {
	// The delimiter policy lives only in blocks.BlockFormatSystemPrompt.
	// The change block prompt references the general format and must not
	// restate the delimiter policy. See TheoryOfBlockFormatGeneral.
	if !strings.Contains(blocks.BlockFormatSystemPrompt, "uncommon Chinese two-character word") {
		t.Fatal("BlockFormatSystemPrompt must state the delimiter policy")
	}
	if strings.Contains(ChangeBlockPrompt, "uncommon Chinese two-character word") {
		t.Fatal("ChangeBlockPrompt must not restate the delimiter policy; the unified BlockFormatSystemPrompt covers it")
	}
	for _, template := range []string{
		"《CHG1", "《ENDRT", "《DELIM1", "《BLOCK1",
	} {
		if strings.Contains(ChangeBlockPrompt, template) {
			t.Fatalf("ChangeBlockPrompt must not display a literal template marker %s", template)
		}
	}
}

func TestChangeBlockPromptPrefersPreciseModifications(t *testing.T) {
	prompt := ChangeBlockPrompt
	if !strings.Contains(prompt, "Prefer Precise Modifications") {
		t.Fatal("ChangeBlockPrompt should contain guidance to prefer precise modifications over WRITE")
	}
	if !strings.Contains(prompt, "WRITE should only be used when creating a new file") {
		t.Fatal("ChangeBlockPrompt should explain when WRITE is appropriate")
	}
	if !strings.Contains(prompt, "existing test file of the same package") {
		t.Fatal("ChangeBlockPrompt should prefer existing test files for new test functions")
	}
}

func TestChangeBlockPromptAppliedMeansEffective(t *testing.T) {
	// An applied change block needs no verification: apply errors come
	// back as explicit feedback, and a disk re-read must never be used
	// as a substitute confirmation.
	prompt := ChangeBlockPrompt
	if !strings.Contains(prompt, "Applied Means Effective") {
		t.Fatal("ChangeBlockPrompt must teach that an applied change block needs no verification")
	}
	if !strings.Contains(prompt, "absence of an error is the confirmation") {
		t.Fatal("ChangeBlockPrompt must name the apply result as the change's confirmation")
	}
	if !strings.Contains(prompt, "Do not re-read a file you just modified") {
		t.Fatal("ChangeBlockPrompt must forbid re-reading a modified file to verify an applied change")
	}
}
