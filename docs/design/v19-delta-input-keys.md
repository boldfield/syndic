# v19 delta: input keys. Leaving on a second press, undo, and a history of what was submitted

Revision 14, December 3, 2026. Author: Fable.

Status: a design delta. It governs over the v5 delta only for the single-press detach named in section 1, in that delta's rule and in its acceptance, and it adds the undo, history and search described here. It edits no design document.

This document changes how the TUI's keyboard behaves in two ways. Leaving the TUI with `Ctrl+C` or `Ctrl+D` takes two presses. The main input gains three things a shell user expects and it lacks: undo, a history of what was submitted, and a search of that history.

It changes nothing in the engine, the control socket or the journal.

## 1. What this replaces, and what it does not

The v5 delta (`docs/design/v5-delta-conversations-revision-tools.md`, section "Keys") says: "`Ctrl+D` on an empty input detaches, exactly as `/quit`", and that `Ctrl+C` clears a non-empty input and detaches on an empty one. Section 2 of this document replaces the single-press detach in those two rules. It also replaces, in the v5 delta's acceptance paragraph, "`Ctrl+D` on an empty input detaches": under this document the second press detaches. "The turn continues" and "`Ctrl+C` never cancels a turn" in that paragraph stand. It replaces nothing else.

Every other rule of the ratified design documents about keys stands, whether or not the code implements it yet: the v5 delta's `Tab`, `Shift+Tab`, `PgUp` and `PgDn`; the v6 delta's rule that the input is not edited while the reviews drawer has the keyboard; v6 addendum 3 section 2 (on the changes tab `up` and `down` select entries, `enter` on an empty input expands or collapses, `home` and `end` are the input's keys when it holds a character); and the attachment contract of the v6 documents. Where this document says a key "does what it does today", it means: what the ratified documents require, and where they are silent, what the code does. This document does not ratify any difference between the code and those documents.

Which component takes a given key press, as the code routes each key today, also stands, except where sections 2 and 3 say otherwise. This document does not restate that routing as one order, because it is not one: it differs by key and by which form is drawn.

## 2. Leaving takes two presses

Today one `Ctrl+D`, or one `Ctrl+C`, closes the TUI from an empty input and from several other states. Both keys sit next to keys used constantly, and `Ctrl+D` is also the input's delete key, so the TUI is closed by accident.

**The rule.** Wherever a press of `Ctrl+C` or `Ctrl+D` detaches today, that press instead arms the exit and shows a notice, and changes nothing else: the question, form, prompt, list, panel, drawer, selection and text on screen stay exactly as they were, and nothing is answered, cancelled, closed or dismissed by it. A press of either key while the exit is armed detaches exactly as `/quit` does today. Any other key press disarms it and is then handled as it always is. Clipboard text that arrives after `Ctrl+V` and changes the input disarms it: the exit is disarmed in the same update that observes the changed input (section 3.3), before anything is drawn and before another message is handled. Nothing else disarms it: not an event from the engine, not a clear of the input by the application (section 3.4), not a message a form sends itself, not a resize, not a mouse event, not the passing of time.

The first press changes the notice and nothing else: not the input, not which component has the keyboard, not a form, question, list, panel, drawer or selection, and not a running turn.

**Armed comes first.** While the exit is armed, the next `Ctrl+C` or `Ctrl+D` detaches whatever now has the keyboard and whatever the input holds. The check is made at the top of the application's update (`update` in `internal/tui/app.go` today), before the message is handed to a form's own update, which is where the apply form and the reason form take their keys, and before any question, chooser, drawer, panel, list or input handler sees the key. A check placed only in the general key handler would be passed by those forms. The armed state belongs to the application, so if a question or a form appeared between the two presses, the second press still detaches and is not given to it.

**Where a press arms.** Exactly where it detaches today:

- the main input when it is empty;
- a yes or no question, when the input under it is empty;
- the apply prompt, in both its forms, when the input under it is empty. Today its handler closes the prompt and then detaches; with this change the first press leaves the prompt open;
- a confirmation or reason prompt whose answer line is empty, in both its forms;
- the conversation chooser, when the input under it is empty;
- the reviews drawer, when the input under it is empty;
- an open panel, when the input is empty.

**What a press does elsewhere is unchanged.**

- `Ctrl+C` on a non-empty main input, or a non-empty answer line of a confirmation or reason prompt, clears it and does not arm. With text typed, three presses of `Ctrl+C` leave: one clears, one arms, one detaches.
- `Ctrl+D` on a non-empty main input or answer line deletes the character under the cursor.
- With the reviews drawer open over a non-empty input, both keys do nothing, as today: the input is not the drawer's to change.
- With a question open over a non-empty input, `Ctrl+C` clears the input and `Ctrl+D` does nothing, as today.
- With the apply prompt open over a non-empty input, both keys close the prompt without applying or discarding, and `Ctrl+C` also clears the input, as today. Neither arms.
- With the conversation chooser open over a non-empty input, `Ctrl+C` clears the input and `Ctrl+D` deletes the character under the cursor, as today, and the chooser stays open. Neither arms.
- The command list and the file list are open only over a non-empty input. With one open, `Ctrl+C` clears the input and `Ctrl+D` deletes forward, as today. Neither arms.
- `/quit` detaches at once.
- Detaching never cancels a turn.

**The notice.** While armed, the notice line reads:

```
Press Ctrl+C or Ctrl+D again to detach. The daemon keeps working.
```

The notice line is, in the normal layout, the line above the input where a refusal is shown today; forms and the too-small terminal are covered below. The notice is drawn there in place of whatever refusal text there is, without changing that text: a refusal that was there, or arrives while armed, is shown again when the exit is disarmed, unless the disarming key clears it as it would have anyway. In a terminal narrower than the notice it is cut at the width like any other line.

**The notice with a form.** The apply prompt and the reason prompt, when drawn as forms, fill the whole input region, the notice line included. Whether a prompt is a form or a plain prompt is chosen when it opens and, as today, does not change while it is open: a form opened at 80 by 24 or more stays a form when the terminal is made smaller, and a plain prompt stays plain when the terminal grows. So the rules below hold at every size from 40 by 10 up, with or without banners, and are applied afresh at every draw. While the exit is armed the first row of the region is the notice and the form is drawn in the rows below it. Arming and disarming change neither the form's selection nor its text, and convert no form into its plain prompt. A form that fills the region draws no refusal line, so under a form there is no refusal text to show again on disarming.

- *The reason form* is one field with no title. The region always has at least two rows, the notice line and one input row: the notice is the first and the field the second. The layout asks for nothing more.
- *The apply form* is a title and three choices. While armed, the layout asks for one more input row than the form asks for today, `max(input rows, applyFormRows + 1)` where today it asks for `max(input rows, applyFormRows)`, so that at a size with room the notice, the title and the three choices are all drawn; the row comes from the active tab's body, as a growing input's rows do, and the status line stays the last line. The form's own rows are the rows below the notice while the exit is armed, and all the rows of the region when it is not. They are filled by one rule, armed or not: with four or more, the title and the three choices; with three, the three choices; with two, the highlighted choice and the choice after it in the form's order, or, when the last choice is highlighted, the choice before it and then it; with one, the highlighted choice alone. Choices are always drawn in the form's order, and the highlighted choice is always drawn. Today a form given too few rows keeps its top rows and loses the ones below, whichever choice is highlighted; that is replaced by this rule, for a form that is armed and for one that is not, so that a small terminal never hides the highlighted choice.

**Below 40 by 10** the TUI draws only its "terminal too small" message. While the exit is armed that message is replaced by `Press again to detach`, which is 21 columns, cut at the width in a terminal narrower than that.

## 3. The line-editing keys

### 3.1 What exists and stays

The main input is a multi-line text area. All of this exists today and is kept as it is:

| Key | Action |
|---|---|
| `Ctrl+A`, `Ctrl+E` | Start, end of the line |
| `Ctrl+B`, `Ctrl+F` | Back, forward one character |
| `Alt+B`, `Alt+F` | Back, forward one word |
| `Ctrl+H`, `Ctrl+D` | Delete the character before, under the cursor |
| `Ctrl+W`, `Alt+Backspace` | Kill the word before the cursor |
| `Alt+D`, `Alt+Delete` | Kill the word after the cursor |
| `Ctrl+K`, `Ctrl+U` | Kill to the end, to the start of the line |
| `Ctrl+Y` | Yank: insert the kill buffer at the cursor |
| `Ctrl+T` | Transpose characters |
| `Alt+U`, `Alt+L`, `Alt+C` | Upper-case, lower-case, capitalise the word |
| `Ctrl+P`, `Ctrl+N` | Up, down one row of the input as wrapped |

The kill buffer is kept as built: the kill keys put what they remove in one buffer; kills made one straight after another add to it, after it for a kill forward and before it for a kill backward; a kill that removes nothing leaves it; `Ctrl+K` at the end of a line removes the line break; yanked text is plain text, so a yanked attachment token attaches nothing; the buffer is in the TUI process only and survives a submit. There is one buffer and no `Alt+Y`. Undo does not change the buffer.

The `Alt` keys reach the TUI only when the terminal sends Option or Alt as Meta. On macOS that is a setting of the terminal program. The README's key table does not say so today; a note is added to it. Nothing in syndic can change the setting.

### 3.2 What an input is

The input is more than its text. It is the text, the cursor, and the pending attachments: the attachment tokens with their paths and positions, and the sizes shown for them. A chosen token and the same characters typed are different inputs. Wherever this document says an input is saved, restored or replaced, it means all of these together.

Three rules follow, used throughout:

- **A restored input** (by undo, or a draft coming back) has the tokens and attachments it had when it was saved. The attached line and the paths a submit would send are those of the saved input.
- **Restoring is logical.** The text area's own scroll position is not part of an input. After any restore or replacement it is worked out afresh, and the cursor is on a row that is drawn.
- **A history entry is text only.** Recalling one, or accepting a search result, gives an input with that text and no attachment, even where the text holds what looks like a token and even where the original submission attached files. The attached line is then empty and a submit sends no attachment paths.

### 3.3 Undo

`Ctrl+_` undoes the last change to the main input and restores the input as it was before that change (section 3.2). The key is the byte `0x1f`, which the key parser reports as `ctrl+_`. Many terminals send that byte for `Ctrl+/` and `Ctrl+7` as well; whether a given terminal or multiplexer sends it for any of the three is the terminal's affair and is not guaranteed.

A step of undo is:

- a run of characters typed one after another with no other key between, however long;
- one key message marked as a paste, which is how a bracketed paste arrives, however many lines it holds. It is a step of its own, apart from any typed run before or after it. A paste the terminal does not mark arrives as typing and is a typed run;
- the clipboard's text delivered after `Ctrl+V`, when it changes the input. The application need not know the type of the message that carries it, which the text area keeps to itself: it recognises the delivery by its effect, a message that is not a key press, is passed to the text area, and leaves the input's text changed. A read of the clipboard that fails or returns nothing changes nothing, so it makes no step and disarms nothing;
- one kill; one yank; one transpose; one change of case; one inserted line break;
- a run of single-character deletions (`Backspace`, `Ctrl+H`, `Ctrl+D`, `Delete`) with no other key between. A deletion that removes a whole attachment token is in the run like any other, and undoing the run restores the token as a token;
- one completion from the command list or the file list. Undoing a file completion removes the token and its attachment;
- a run of recalls from the history (section 3.4), however many `Ctrl+P` and `Ctrl+N` presses it takes. Moving the cursor, including by row with those same keys inside a recalled entry, and any other key that changes neither the text nor the attachments, does not break the run. An edit in the sense of section 3.4 does, and so does an accepted search, which is a step of its own. Undoing a run restores the input from before the first recall of it;
- one accepted search (section 3.5);
- one clear of the input by `Ctrl+C`, wherever that key clears the main input or the answer line of a plain prompt. Undoing it restores the input as it was before the clear. The cleared text does not go to the kill buffer. The inputs shown while a search is in progress are not steps: an accepted search is exactly one step, and a cancelled one is none.

What a step keeps is the input as it was before the change, which is what undoing the step restores. A step's size is the size of that saved input: its text and the paths of its attachments. So a large paste into a small input makes a small step, and the next new step after it makes a large one.

At most the last 100 steps are kept, and at most 8 MiB in all of them together, counted in bytes of UTF-8. When a new step would pass either bound, the oldest steps are discarded until both hold; a single step whose size is over 8 MiB empties the list: it and every step before it are discarded, and nothing before it can be undone. Keeping the earlier steps without it would let an undo jump back past a large input and remove it unasked. It follows that a new step begun on an input that is itself over 8 MiB is such a step: beginning it empties the list. A change that continues a run already begun begins no step and discards nothing, so typing that carries one run past the bound is still undone as that run. There is no redo. With nothing to undo the key does nothing.

A step that would change nothing is not a step: a key that leaves the text and the attachments as they were adds none.

The steps are discarded:

- at every submission attempt (section 3.4 defines it), whether or not it was refused;
- when `Ctrl+N` returns a walk to its draft (section 3.4): the steps made since the walk began that are still kept are discarded. Steps from before the walk that are still kept stay, and one already discarded under the bounds does not come back. The next `Ctrl+_` undoes the newest step that is left, or does nothing;
- when the conversation on screen changes, by `/new`, `/switch` or the conversation chooser;
- when a confirmation or reason prompt takes the input for its answer line, and again when it gives it back. Undo inside the prompt never reaches the prompt's own earlier answer or the main input's text, and undo afterwards never reaches the answer.

Undo is the main input's. While a form, a question, the conversation chooser or the reviews drawer has the keyboard, `Ctrl+_` does nothing.

### 3.4 History

**What is kept.** The TUI keeps the texts of the submission attempts made from the main input in this process, oldest first, each exactly as it stood in the input, leading and trailing white space included, and compared exactly. A text is added at a *submission attempt*. That is defined by where the key goes and not by the key: it is the point at which the application's handling of `Enter` for the main input (`enter` in `internal/tui/app.go` today) takes the input's text as a line, the text holding at least one character that is not white space and no confirmation or reason prompt being open, before the text is looked at in any other way. An `Enter` that something else takes is not a submission attempt, whatever the input holds: the conversation chooser, the reviews drawer, a question, the apply prompt in either form, the reason form, the changes tab when it takes `Enter` for its selection, an active search (section 3.5), or any other component that has the keyboard. Such an `Enter` is not a submission attempt: it adds nothing to the history, and it does not discard the steps of undo as an attempt does. What the component then does is still under the other rules of section 3.3: a chooser selection that changes the conversation discards the steps, as does a plain reason prompt ending, and an accepted search is a step under the bounds like any other. So the history holds prompts and command lines, including those refused by the engine and those refused locally, for example when the engine is not connected. It does not hold an answer to a confirmation or reason prompt. A submission the TUI sends again by itself, as after a provisional confirmation, adds nothing. A text equal to the newest entry is not added again. At most the newest 500 are kept, and at most 1 MiB of text in all, counted in bytes of UTF-8; the oldest are discarded first, and a text larger than 1 MiB by itself is not kept.

The history and the kill buffer belong to the TUI process, not to a conversation: they survive `/new`, a switch of conversation and a reconnection to the engine. The steps of undo, a walk, a search and the lists-stay-closed state of a recalled entry belong to the input as it stands; `/new` and a switch of conversation end them, and a reconnection does not touch them.

The history is in memory only. It is not written to disk and is empty when the TUI starts. A prompt is the user's own content and may hold anything; keeping it in a file outside the journal is a decision this document does not take.

**Walking.** The rows of the input are its rows as wrapped and drawn, so a long line with no line break has several.

- `Ctrl+P` with the cursor on the first row of the whole input replaces the input with the next older entry, the cursor at its end. `Ctrl+N` with the cursor on the last row replaces it with the next newer one, the cursor at its end. On any other row they move the cursor a row, as today. An input of one row is on its first and last row at once.
- The first recall of a walk saves the input as the draft. `Ctrl+N` from the newest entry restores the draft, its cursor where it was, and ends the walk. `Ctrl+P` at the oldest entry does nothing. With no walk under way, `Ctrl+N` on the last row does nothing.
- A recalled entry may be edited. An edit changes the input only, never the entry, and the walk continues from the entry that was recalled.
- A recalled entry of several rows has the cursor at its end, so `Ctrl+P` then moves up within it, and recalls the next older entry only from its first row.
- The command list and the file list do not open on a recalled entry until it is edited. An entry is edited when the input's text or its pending attachments change. Moving the cursor, scrolling, a yank with an empty buffer, a deletion that removes nothing and a change of case that changes no character are not edits. `Ctrl+C` clearing the entry ends this state and opens no list. Without this, a walk through the history would open and close a list at every command line it passed, and `Up`, `Down` and `Tab` would act on that list. This is new: today a list opens whenever the input's text calls for one.
- Today the command list and the file list take `Up`, `Down`, `Tab` and `Esc`, and leave `Ctrl+P` and `Ctrl+N` to the input, where they move by row. With a list open on typed text, `Ctrl+P` and `Ctrl+N` follow the same rule as without one: they walk the history from the first and the last row and otherwise move by row. A recall replaces the typed text, which becomes the draft, and the list closes.
- While a confirmation or reason prompt has the input, `Ctrl+P` and `Ctrl+N` only move by row.
- `Ctrl+P` and `Ctrl+N` walk the history only when the main input has the keyboard. While a form, a question, the conversation chooser or the reviews drawer has it, the two keys do what they do there today and no entry is recalled.

**Where a walk ends.** A walk ends when `Ctrl+N` restores the draft; the draft is then simply the input, an edit to it is an ordinary edit, and the next `Ctrl+P` begins a new walk from the newest entry with the input as it then is for its draft. A submission attempt ends the walk and discards the draft. So does `Ctrl+C` clearing the input; undoing that clear restores the input that was cleared, and the walk stays ended. Any undo that restores an input ends a walk under way, whatever step it undoes: a recall, an edit made to a recalled entry, or anything else. A press of `Ctrl+_` with nothing to undo does nothing, to a walk as to everything else. The input it restores is then simply the input: `Ctrl+N` on its last row does nothing, and the next `Ctrl+P` on its first row begins a new walk from the newest entry with that input for its draft.

An input restored by undo is not a recalled entry: the lists open on it as its text calls for, as they would had it been typed.

**When the application clears the input.** The TUI clears the input by itself in places, most often when the reply to a successful submission arrives, which can be some time after the attempt. Whatever the user did to the input in between is lost, as today. Any such clear ends a walk and discards its draft, cancels an active search without restoring its draft, ends the lists-stay-closed state, discards the steps of undo, and adds nothing to the history. It is not a key press and does not disarm an armed exit. A clear by `Ctrl+C` is not one of these clears, though the code clears through the same helper today (`clearInput`): it makes a step of undo, subject to the bounds of section 3.3 like any other step, and it does not discard the steps of undo as an application clear does.

### 3.5 Search of the history

`Ctrl+R` on the main input starts a search backwards through the history, when the history holds at least one entry. With an empty history it does nothing: no search starts, the notice does not change and nothing is saved. Otherwise it saves the input as the search's draft. While the search is active the notice line reads

```
(reverse-i-search)`<what was typed>': 
```

in place of any refusal text, as in section 2, and the input shows a history entry or the draft, as follows. What is shown is called the preview.

- **Start.** Nothing is typed and the preview is the draft.
- **A printable character**, a space included however the key parser reports it, is added to what was typed. A key message that holds several characters and is not marked as a paste, which is how an unmarked paste and fast typing can arrive (section 3.3), adds all of them in order, and the search is then made once, for the whole string; it is not one of the other keys below. If such a message holds a character that is not printable, the whole message is one of the other keys: it accepts, and is then handled as it always is. The search string is everything typed so far. The search looks for an entry that contains the search string as one unbroken run of characters, comparing character by character under Unicode simple case folding and without normalising combining characters: first the entry in the preview, if the preview is an entry, then each older one in turn; if the preview is the draft, from the newest entry. It does not wrap to the newest after the oldest. If one is found it becomes the preview. If none is found the preview and its cursor stay as they were and the notice begins `(failing reverse-i-search)`.
- **`Backspace`** removes the last character typed and searches again from the newest entry. When nothing is left typed, the preview is the draft and the notice is the plain one. With nothing typed it does nothing: the search stays active and the draft is untouched.
- **`Ctrl+R` again**, with something typed, looks from the entry older than the preview, or from the newest if the preview is the draft, for the next match. If there is none the preview stays and the notice says `failing`. With nothing typed it does nothing.
- **The cursor** in a preview that has just been found is at the start of the last place in the entry where the search string occurs, as an offset in runes of the entry. A preview kept after a failure keeps its cursor.
- **`Enter`** ends the search and accepts: the preview becomes the input. It does not submit; a line here is a turn, which costs money and time, and a second `Enter` submits it. If the preview was the draft, the input is the draft restored and nothing was accepted.
- **`Esc`, `Ctrl+G` and `Ctrl+C`** end the search and restore the draft. `Ctrl+C` does nothing else: it does not clear the draft and does not arm the exit.
- **Any other key**, and a key message marked as a paste, ends the search by accepting and is then handled as it always is. So `Ctrl+E` accepts and moves to the end of the line, and pasted text is inserted into the accepted entry at the cursor. `Ctrl+D` is such a key: on an accepted entry it deletes the character under the cursor, and when what is left in the input is empty, because the preview was an empty draft, it arms the exit. `Ctrl+V` is such a key; the clipboard's text arrives later, as a message of its own.
- **Clipboard text arriving while a search is active**, because `Ctrl+V` was pressed and a new search begun before it came, ends the search by accepting and is then inserted at the cursor. The accepted search and the paste are two steps of undo.

An accepted entry is text only (section 3.2) and is one step of undo. Undoing it restores the search's draft and ends any walk, as undoing a recall does. After accepting, a history walk continues from the accepted entry, with the search's draft as the walk's draft; if a walk was already under way when the search began, its draft is kept instead. As in any walk, `Ctrl+P` recalls the next older entry only from the first row, and the cursor of an accepted entry is at the match, which may be on a later row.

A search that ends with the draft as its preview, by `Esc`, `Ctrl+G` or `Ctrl+C`, or by `Enter` or another key when no entry was found, accepts nothing: it makes no step of undo and leaves a walk exactly where it was before the search.

**The lists after such a search.** With the draft, the state of the command list and the file list is restored as it was when the search began: whether a list was open; a list closed by `Esc` on that text stays closed; and a draft that was a recalled or accepted entry not yet edited is still one, so the lists stay closed on it. The entries of a list that is open again are worked out afresh from the text. Its selection is the entry that was selected when the search began, where that entry is still listed, and the first entry otherwise. The same holds for the lists when `Ctrl+N` returns a walk to its draft.

**Ownership.** While a search is active it has the keyboard ahead of the active tab and the lists, and ahead of two things the application does with a key before the input sees it today: its handling of a key message marked as a paste, and the `?` key on an empty input, which shows the short help. During a search `?` is a printable character and is added to what was typed, and a marked paste accepts, as above. The command list and the file list do not open on a preview, whatever its text. After accepting, they stay closed until the input is edited, in the sense section 3.4 defines, as for a recalled entry.

`Ctrl+R` starts a search only when the main input has the keyboard: not while a form, a question, a confirmation or reason prompt, the conversation chooser or the reviews drawer has it. There it does nothing. A panel shown in place of the tab takes only the scroll keys and leaves the input its keys, so a search starts with a panel open as a walk does, and `Esc` then cancels the search and leaves the panel.

If one of those components takes the keyboard while a search is active, by a mouse click opening the drawer or by a question, an apply prompt or a confirmation arriving, the search is cancelled first: the draft is restored, and then the other component takes the keyboard. A panel opening during a search does not end it.

There is no forward search (`Ctrl+S`), which many terminals take for themselves.

## 4. The other text fields

- **The reason prompt** (`/override`, `/release`). Outside plain mode it is a one-line form field with its own editing keys, which cover the table of section 3.1 apart from `Ctrl+Y`, `Ctrl+T`, the case keys and the row keys. It gets no kill buffer, undo, history or search: the field is another library's component and does not expose what those need. In plain mode, which is a terminal without colour or one smaller than 80 by 24, the reason is typed in the main input as the prompt's answer line. It then has the editing keys and the kill buffer of section 3.1 and undo with the lifetime section 3.3 gives it, and neither the history nor its search.
- **The conversation chooser's filter** takes typed characters, including digits, punctuation and spaces, and `Backspace`, as today.

## 5. Not in this document

A ring of kills with `Alt+Y`. Redo. Forward search. A history kept across runs or shared between terminals. Seeding the history from the open conversation's earlier prompts. Vi keys. Any change to `Up`, `Down`, `PgUp`, `PgDn`, `Home` or `End`. `Ctrl+L`.

## 6. Open choices

Each is decided above; a reviewer may argue the other way.

- **O1. Either key confirms.** After `Ctrl+C` arms the exit, `Ctrl+D` detaches, and the reverse.
- **O2. No timer on the armed state.** It lasts until another key is pressed.
- **O3. History in memory only.**
- **O4. `Enter` in a search does not submit.**
- **O5. `Ctrl+P` and `Ctrl+N` walk the history only from the first and last row.**
- **O6. One kill buffer, no ring**, as built.
- **O7. Lists stay closed on a recalled or accepted entry until it is edited.** The alternative opens and closes a list at every command line a walk passes.
- **O8. Below 40 by 10 the too-small message says the exit is armed.** The alternative shows nothing there.
- **O9. With a list open, `Ctrl+P` and `Ctrl+N` still walk the history.** The alternative makes the same key do two things by whether a list happens to be showing.
- **O10. A clear by `Ctrl+C` can be undone.** With two presses to leave, a user who presses `Ctrl+C` until the TUI closes loses a typed draft at the first press; undo brings it back. This is for the main input and for the answer line of a plain prompt. The reason form's field has no undo (section 4).
- **O11. `Ctrl+R` with an empty history does nothing.** The alternative starts a search that can only fail.
- **O12. Any undo ends a walk.** The alternative keeps the walk's position through an undo, which needs the position saved with every step.

## 7. Acceptance

Leaving:

- On an empty main input one `Ctrl+D` does not close the TUI and the notice is shown; a second `Ctrl+D` closes it. The same with `Ctrl+C`, and with one of each in either order.
- After arming, a typed letter removes the notice and is in the input. With the input emptied again, one press arms and does not close.
- An engine event, a resize and a mouse event between the two presses do not disarm.
- With text typed, `Ctrl+C` clears and shows no notice; `Ctrl+D` deletes forward. Text typed, then `Ctrl+C` twice, then a letter, then `Ctrl+_` twice: the letter is gone and then the cleared text is back, with its cursor and attachments.
- For each state in "Where a press arms", with the input under it empty: one press does not close the TUI, and after it the state is unchanged. The apply prompt is still open and unanswered; the question is still open and unanswered; the reason prompt is still open with its empty answer line; the conversation chooser shows the same filter and selection; the drawer shows the same turn and round; the panel is at the same row. A second press closes the TUI.
- Armed on an empty input, then a question arrives from the engine: the next `Ctrl+D` detaches and the question is not answered.
- With the drawer open over a non-empty input, `Ctrl+C` and `Ctrl+D` do nothing, the input is unchanged and nothing is armed. With a question open over a non-empty input, `Ctrl+D` deletes nothing and arms nothing.
- With the apply prompt open over a non-empty input, each key closes the prompt, sends no apply or discard request and arms nothing. With the conversation chooser open over a non-empty input, `Ctrl+C` clears the input, the chooser stays open and nothing is armed. With the command list open, `Ctrl+C` clears the input and nothing is armed.
- `/quit` closes at once. A turn open when the TUI detaches is not cancelled.
- A refusal shown before arming is covered by the notice and shown again after a disarming key that does not clear refusals. A refusal that arrives while armed is not shown until then.
- The apply form opened at 80 by 24 and the exit armed: the notice, the title, the three choices and the status line are all drawn. Then shrunk, still armed, to 40 by 10, without and with banners: the notice, the highlighted choice and the status line are drawn, and the highlighted choice is the one it was. Moving the highlight there draws the newly highlighted choice. Grown back and disarmed: the form is as it was before arming.
- The apply form, not armed, at 40 by 10: the highlighted choice is drawn, whichever of the three it is, and moving the highlight draws the newly highlighted choice. At 80 by 24, not armed, the title and the three choices are drawn as today.
- The apply form armed where the layout gives it two rows below the notice, by a terminal of that size or by the layout driven directly: with the first choice highlighted the first and second are drawn; with the second, the second and third; with the third, the second and third. With one row, the highlighted choice alone.
- The reason form opened at 80 by 24 with the exit armed, then shrunk to 40 by 10 with banners: the notice and the field are both drawn, the status line is last, and the field's text is unchanged.
- Below 40 by 10: one press does not close the TUI and the message drawn is the armed one; two presses close it. At 39 columns the line drawn is exactly `Press again to detach`; at 20 columns it is exactly its first 20 columns.
- Armed inside a form, a message the form sends itself does not disarm, and the second press detaches without the form's handler seeing it. This holds for the apply form and for the reason form, each of which takes its keys in its own update.
- `Ctrl+V`, then `Ctrl+C` on the empty input before the clipboard's text arrives: the exit is armed; when non-empty text arrives the notice is gone, the text is in the input, and one `Ctrl+D` deletes forward or does nothing and does not close the TUI.
- Armed, then a delayed successful reply clears the input: the exit is still armed and the next `Ctrl+D` detaches.
- `/help` states the two-press rule and lists `Ctrl+_`, `Ctrl+P`, `Ctrl+N` and `Ctrl+R`, and no longer says that one press detaches.

Kept as built:

- Each kill key followed by `Ctrl+Y` restores the removed text; two kills in a row accumulate in the right order; a cursor movement between two kills makes the second replace the first; the buffer survives a submit; a yanked token attaches nothing. `Alt+Delete` kills as `Alt+D` does.
- Every other key in the table of section 3.1 does what it did.

Undo:

- A typed word, then `Ctrl+_`: the word is gone and the cursor is where it began. A paste, a kill, a yank, a recall and an accepted search are each undone by one press.
- Choose a file from the file list, then `Ctrl+_`: the token is gone, the attached line no longer lists the file, and a submit sends no attachment path.
- Delete a chosen token with `Backspace`, then `Ctrl+_`: the token is back as a token, the attached line lists the file, and a submit sends its path. With two tokens for the same path, deleting one and undoing leaves two tokens and one path.
- Typed `abc`, then a bracketed paste of `def`: the first `Ctrl+_` leaves `abc`, the second leaves nothing. A bracketed paste of three lines is undone by one press. Several characters arriving in one unmarked key message are part of the typed run around them.
- The byte `0x1f` fed through the real key parser is handled as undo.
- `Ctrl+P` three times, then `Ctrl+_`: the draft is back and the walk is over. `Ctrl+P` twice, `Ctrl+N` once, then `Ctrl+_`: the same. A typed word, then `Ctrl+P`, `Ctrl+N` back to the draft, then `Ctrl+_`: the word is gone.
- A history holding a two-row entry and an older one: `Ctrl+P` recalls the two-row entry, `Ctrl+P` moves to its first row, `Ctrl+P` recalls the older one, then one `Ctrl+_` restores the draft.
- `Ctrl+P`, an edit, `Ctrl+P`, then `Ctrl+_` three times: the edited entry, the unedited entry, the draft.
- A walk under way with no step of undo kept, the steps having been discarded under the bounds: `Ctrl+_` does nothing and the walk goes on, so `Ctrl+N` still returns towards the draft.
- A history of two entries. `Ctrl+P` twice, so the older entry is shown, an edit, then `Ctrl+_`: the older entry is shown unedited and the walk is over. `Ctrl+N` then does nothing. `Ctrl+P` then shows the newest entry, not one older than the entry shown, and `Ctrl+N` after it brings the older entry's text back as the draft.
- A typed word, then a walk during which edits making more than a hundred distinct steps of undo are made, then `Ctrl+N` back to the draft: `Ctrl+_` does nothing, and the word stays.
- `Ctrl+Y` with an empty buffer, and `Backspace` at the start of the input, add no step.
- A typed word, then a bracketed paste larger than 8 MiB, then `Ctrl+_`: the paste is gone and the word stays. A typed word, a paste larger than 8 MiB, then `Ctrl+C`, then `Ctrl+_`: nothing happens and the input stays empty, because the step that would restore the cleared input is over the bound and emptied the list.
- A bracketed paste larger than 8 MiB into an empty input, then a typed letter, then `Ctrl+_`: nothing happens, and the letter stays, because the letter began a step whose saved input is over the bound. Text larger than 8 MiB arriving as typing into an empty input, then a letter typed with no other key between, then `Ctrl+_`: the input is empty, because all of it was one run and the input that run saved was the empty one.
- A hundred and one steps: the oldest cannot be undone. Steps whose saved text passes 8 MiB together: the oldest are gone and the newest remain.
- `/new`, `/switch` and a choice in the conversation chooser: `Ctrl+_` then does nothing, `Ctrl+P` shows the newest entry of the same history as before, and `Ctrl+Y` inserts the same buffer as before.
- More presses than there are steps leave the input as it was at the first step and do nothing more.
- After a submission attempt that was refused and left its text in the input, `Ctrl+_` does nothing. After a clear by `Ctrl+C` it restores the cleared input, and `Ctrl+Y` does not insert the cleared text.
- In plain mode: type text, run `/override` so the reason prompt takes the input, type a reason, `Ctrl+_` until it does nothing: the answer line is empty and the earlier text has not appeared. After the prompt ends, `Ctrl+_` does not bring the reason back. With the prompt open: type a reason, `Ctrl+C`, `Ctrl+_`: the reason is back. Close the prompt and open it again: `Ctrl+_` brings back nothing of the earlier answer.

History:

- Three one-row submissions, then `Ctrl+P` three times, show them newest first; a fourth press changes nothing; `Ctrl+N` walks back and ends on the draft, its text, cursor and attachments unchanged.
- A draft with a chosen file, a walk away and back: the attached line lists the file again and a submit sends its path. A recalled entry whose original submission attached a file shows an empty attached line and submits no path.
- A submission refused by the engine, one refused locally with the engine not connected, and a command line are all in the history. Submitting the same text twice running adds one entry. An answer to a reason prompt is not in the history. A provisional confirmation that sends the submission again adds no entry.
- With the apply form open over an input holding text, `Enter` answers the form: the history gains no entry, and `Ctrl+_` afterwards still undoes the last step made to that text. With the conversation chooser open over an input holding text, `Enter` adds no entry to the history.
- With the conversation chooser open, `Ctrl+P` and `Ctrl+N` do what they do there today and the input's text is unchanged.
- In an input of three rows made by one long line, `Ctrl+P` on the third row moves to the second without touching the text, and on the first row recalls.
- A recalled entry of two rows: the first `Ctrl+P` after it moves to its first row, the second recalls the next older entry.
- A history of a prompt, then `/help`, then a prompt: `Ctrl+P` three times shows all three, and the command list is not open at any of them. `Backspace` on the recalled `/help`, leaving `/hel`, opens the command list as typing `/hel` would.
- With the command list open on the typed text `/he`, `Ctrl+P` shows the newest entry and the list is closed; `Ctrl+N` brings `/he` back and the list is open again.
- Draft `abc`, `Ctrl+P`, `Ctrl+N`, type `d`, `Ctrl+P`, `Ctrl+N`: the input is `abcd`, with the cursor after `d`. The same with a chosen file in the draft keeps the file.
- A submission whose reply is delayed: after the attempt, type text and `Ctrl+P`; when the successful reply arrives the input is empty, `Ctrl+_` does nothing, `Ctrl+N` does nothing, and the history has gained one entry, the submission.
- `Ctrl+C` on a recalled entry clears it; the next `Ctrl+P` shows the newest entry. `Ctrl+C` on a recalled `/help`, then `Ctrl+_`: `/help` is back, the command list is open, and `Ctrl+P` shows the newest entry.
- Recall, then `Ctrl+_`: the earlier input is back, and `Ctrl+P` then shows the newest entry.
- On a recalled `/help`, and on a recalled text holding `@` and a file name: moving the cursor, `Ctrl+Y` with an empty buffer, `Ctrl+D` at the end of the text and a change of case on a word with no letters open no list. The first change to the text does what typing the resulting text would.
- Two submissions that differ only in trailing white space are two entries.
- The history holds no more than 500 entries and no more than 1 MiB, the oldest going first, and nothing is written to disk by any of this.

Search:

- `Ctrl+R`, then letters matching the newest and an older entry: the preview is the newest, whatever the letters' case, and the notice shows what was typed. `Ctrl+R` again shows the older one; again, with no older match, the notice says `failing` and the preview stays.
- A further letter that the preview does not contain but an older entry does moves the preview to that older entry, not to a newer one.
- Letters that match nothing from the start: the preview is the draft and the notice says `failing`. A letter that ends all matches leaves the last matching preview and says `failing`; `Backspace` then returns to a match found from the newest entry.
- `Backspace` to nothing typed: the preview is the draft and the notice is the plain one. A further `Backspace` changes nothing: the search is still active and the draft has lost no character. `Ctrl+R` with nothing typed changes nothing. `Ctrl+R` with an empty history starts no search: the notice is unchanged, and a letter typed next is in the input.
- An entry holding what was typed twice: the cursor is at the start of the second.
- A search just started, its preview the draft, then one key message holding the characters `foo`, not marked as a paste: the search is still active, what was typed is `foo`, and the preview is the newest entry that holds it. A history of `xfoo old` and then `xfoo new`: a search for `x`, `Ctrl+R` to reach the older entry, then one such message holding `foo`: the preview stays the older entry, since the search looks from the preview towards older entries.
- Typed `/r`, a prefix that several commands match, with the command list open and `/release` selected, which is not its first entry, then `Ctrl+R`, a letter and `Esc`: the input is `/r`, the list is open and `/release` is selected. The same after `Ctrl+P` and `Ctrl+N` back to the draft. With the file list open on `@` followed by characters that several files of the test's workspace match, and an entry other than its first selected, and the files changed during a search so that the list's order differs: after `Esc` the same file is selected; with that file gone, the first entry is. Typed `/he` with the list closed by `Esc`, then `Ctrl+R` and `Esc`: the list is still closed. A recalled `/help`, not edited, then `Ctrl+R` and `Esc`: the input is `/help`, no list is open, and the walk is where it was.
- `?` typed during a search begun on an empty input is added to what was typed and the short help is not shown. One key message holding `a`, a tab and `b`, not marked as a paste, during a search: the search ends by accepting.
- `Enter` leaves the preview in the input and no submit request is sent. `Esc`, `Ctrl+G` and `Ctrl+C` each restore the draft with its cursor and attachments, and `Ctrl+C` arms nothing.
- A search begun on a draft with a chosen file: while a preview is shown the attached line is empty; after `Esc` it lists the file and a submit sends its path; after `Enter` it is empty and `Ctrl+_` brings the draft and the file back in one press.
- Several previews, then `Enter`, then `Ctrl+_` once: the draft is back. Several previews, then `Esc`, then `Ctrl+_`: the step undone is the one from before the search.
- A preview that is a command line or holds `@` opens no list, during the search and after `Enter`, until an edit as section 3.4 defines it. A search for `help` accepted on `/help` with `Enter`, then `Ctrl+E`, which opens no list, then `Backspace`: the input is `/hel` and the command list opens as typing `/hel` would.
- A bracketed paste of two lines during a search: the search ends, the preview is the input and the pasted text is in it at the cursor.
- With the mouse on, a click that opens the drawer during a search: the input is the draft and the drawer has the keyboard. A question arriving during a search: the input is the draft and the question is open.
- `Ctrl+R` with a question, a form, a reason prompt, the conversation chooser or the drawer open does nothing. With a panel open it starts a search; a command's reply opening a panel during a search leaves the search active; `Esc` cancels the search and the panel stays.
- An apply prompt arriving during a search, and a provisional confirmation arriving during one: the input is the draft and the prompt has the keyboard.
- A search string holding a space finds an entry holding those words with that space, and not one holding them further apart. `foo` finds `Foo`, and `é` finds `É`; a letter with a combining accent does not find the single precomposed character.
- `Ctrl+D` during a search on a preview that is an entry: the search ends, the entry is in the input and the character under the cursor is gone. On an empty draft with no match: the search ends and the exit is armed.
- After `Enter` on a preview of one row, `Ctrl+P` shows the entry older than it. After `Enter` on a preview whose match is on its second row, `Ctrl+P` moves to the first row and a second `Ctrl+P` shows the older entry.
- `Enter` on a preview, then `Ctrl+_`: the draft is back, and `Ctrl+P` then shows the newest entry.
- A search during a walk, ended by `Esc`: `Ctrl+P` shows the entry older than the one the walk was on, and `Ctrl+_` undoes the step from before the search.
- A letter that ends all matches leaves the cursor where it was in the preview.
- `Ctrl+V`, then `Ctrl+R` and a letter before the clipboard's text arrives: when it arrives the search has ended, the input is the preview with the text inserted at the cursor, one `Ctrl+_` removes the text and a second restores the draft.
- A search active when a delayed successful reply clears the input: the search is over, the input is empty and the draft does not come back.

Design rules kept:

- A test of the v5 delta's acceptance criterion "`Ctrl+D` on an empty input detaches and the turn continues" is changed to press twice, and is not deleted; the turn still continues. Every other existing test that asserts one press of `Ctrl+C` or `Ctrl+D` detaches is changed to the two-press rule in the same way, and none is deleted.
- The requirements of v6 addendum 3 section 2 for `up`, `down`, `enter`, `home` and `end` on the changes tab are not changed by this document; a test of this feature does not assert the contrary.
- The README's key table and `/help` state the two-press rule, undo, the history keys and the search; the README carries the note about Option as Meta.

## 8. Review history

All on December 3, 2026.

| Revision | Size in bytes | SHA-256 | Outcome |
|---|---|---|---|
| 1 | 14,218 | `7dc578451edd370f833bfd474865c89daebafaf09c7417da9f9cb9d01e877db2` | Blocked by Codex on nine points |
| 2 | 26,541 | `df54495010c068a903b610cdd19323b9fea26537ac70f10b1c1f73037e08ce1f` | Blocked by Codex on five points |
| 3 | 32,735 | `70317159ab3c53ad8a7f6e45409b033ddfd7bb793fc65ea326c5931b7ba17475` | Approved by Codex; reviewed by syndic, which asked for the changes of revision 4 |
| 4 | 39,615 | `38eae6f05688e23c3d62ed14bf6114d9e6ea15baa88cd71ebe44c5830d7a108a` | Blocked by Codex on three points |
| 5 | 41,114 | `b5598f59b5f2e4904b07bae235c627a998cb368f5a6b0574ba94f0a44cf9b2c3` | Blocked by Codex on two acceptance cases |
| 6 | 41,538 | `e8bef235a1c7743fcf7b12d6e3b57b1c0fea079d50a6a8523823f4e366781870` | Approved by Codex; reviewed by syndic, which asked for the changes of revision 7 |
| 7 | 44,049 | `7581aa9af6789e374f81b13ad432c25ad5b293027cdc638b0e350f508ddb2b6e` | Blocked by Codex on one acceptance case |
| 8 | 45,025 | `f3b71bf923cc9d38f23a719c739ad46ee6823d119ecb6f812e13ec0f7cfa4020` | Approved by Codex; reviewed by syndic, which asked for the changes of revision 9 |
| 9 | 49,756 | `e3bb45ae2f62ccc7fee663ba5e9abbb5279a31fa2ebe97ed13278514ff0f5419` | Blocked by Codex on three points |
| 10 | 51,685 | `ab4b82d0b305f3a17d2aa794af98d05cdbea8e2e7284500cbe4b7a71ccbeeaee` | Approved by Codex; reviewed by syndic, which asked for the change of revision 11 |
| 11 | 55,231 | `1582e246f403fdf51ae2f218bbc8869675f12aa6609023685a605ef6aae4f2ff` | Blocked by Codex on two points |
| 12 | 56,029 | `51facbd17be2d8446363355d69c8e1cbfcafafb5bed0d4c1b5620f865aaa2a07` | Blocked by Codex on one acceptance case |
| 13 | 56,384 | `957711c4dd842f8abc6650eba34f208affe32cbb2cbb0ded78ccf0e3d7881293` | Approved by Codex; reviewed by syndic, which asked for the change of revision 14 |
| 14 | | | The current text. A text cannot hold its own hash; its size and hash are in the record of its approval. |

What each revision changed in answer to the round before it:

- **Revision 2**, answering Codex on revision 1: the kill buffer and yank described as built; section 2 defined by who has the keyboard, with the first press changing nothing; the ratified key rules preserved by name; an input defined as text, cursor and attachments; history boundaries on wrapped rows; the search's transitions, ownership and undo step; the submission attempt as the one boundary; the notice's layout.
- **Revision 3**, answering Codex on revision 2: the empty-input condition on the apply prompt and the chooser; the lists described as they are, and the rule with a list open (O9); the notice with each form at every size; the too-small message (O8 reversed); the end of a walk on returning to the draft; clipboard text during a search; the application clearing the input.
- **Revision 4**, answering syndic on revision 3: the status line; `/help` beside the README; the shorter too-small message; a run of recalls as one step of undo, and the steps of a walk discarded on returning to the draft; what counts as an edit; pastes in terms the application can observe, and clipboard text disarming the exit; the search's matching stated exactly, the space key and `Ctrl+D`; bounds in bytes on undo and history; where the armed check is made; lifetimes across `/new`, a switch and a reconnection; an application clear and the armed exit; search with a panel open; logical restore; the mode of a prompt fixed when it opens; the undo key's byte.
- **Revision 5**, answering Codex on revision 4: returning to the draft discards only the walk's steps still kept and brings back none already discarded; cursor movement does not break a run of recalls, an edit does; the search acceptance case speaks of an edit, not of typing. Also the two optional notes: offsets in runes, and attachment paths counted in the undo bound.
- **Revision 6**, answering Codex on revision 5: two acceptance cases corrected, the one that fills the undo bound during a walk and the one that edits a search-accepted `/help`. No rule changed.
- **Revision 7**, answering syndic on revision 6 and two rulings of the operator: the v5 acceptance criterion this replaces is named, and its test is kept and changed; a step over the bound empties the undo list; `Backspace` in a search with nothing typed does nothing; small wording. By the operator: this is a design delta, v19, and not a feature document; and a clear by `Ctrl+C` is a step of undo (O10).
- **Revision 8**, answering Codex on revision 7: a step's size is defined as the size of the input it saves, from before the change, and the acceptance cases for the bound follow that; the plain reason prompt's case exercises the undoable clear.
- **Revision 9**, answering syndic on revision 8: a key message of several characters during a search adds them all; any undo ends a walk (O12); a submission attempt is defined by where `Enter` goes, and an `Enter` another component takes is not one; `Ctrl+R` with an empty history does nothing (O11); which choices the apply form draws in two rows and in one. Also its optional notes: how clipboard text is recognised; the history keys only where the main input has the keyboard; the undoable clear is not the reason form's; an input over the undo bound; the order of the open choices.
- **Revision 10**, answering Codex on revision 9: an oversized step is one newly begun on an input over the bound, and a run carried past the bound is still one run; the search case for a message of several characters is stated from a fresh search, with a second case for a search already advanced; an `Enter` another component takes is not a submission attempt, and the other rules for discarding steps still apply to what that component does. Also the optional note: only an undo that restores an input ends a walk.
- **Revision 11**, answering syndic on revision 10: the state of the lists when a search is cancelled, or a walk returns to its draft, is restored as it was. Also its optional notes: a search takes keys ahead of the paste branch and of `?`; where the armed check is made, so the forms cannot pass it; the clipboard's disarming stated as it can be observed; a clear by `Ctrl+C` is not an application clear; the apply form's small layout replaces today's clipping; the other tests of a single press; a message of several characters holding one that is not printable. And Codex's note on revision 10: "the next new step".
- **Revision 12**, answering Codex on revision 11: a clear by `Ctrl+C` makes a step under the bounds like any other; the acceptance case for a restored selection uses a prefix that several commands match. Also its optional notes: which rows the apply form loses today, and a case for the file list.
- **Revision 13**, answering Codex on revision 12: the file-list acceptance case uses a query the list opens on; the command case names the selected entry.
- **Revision 14**, answering syndic on revision 13: the apply form's small layout is one rule for a form that is armed and one that is not. Also four of its optional notes: the row request as an expression; `/switch` named; the bounds counted in bytes of UTF-8; no refusal line under a form.
