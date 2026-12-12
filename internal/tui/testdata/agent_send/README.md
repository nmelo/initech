# Agent send fixtures

The local frames come from isolated terminal sessions. The original Codex idle and update screens use Codex CLI 0.169.0. Files marked 0170 use 0.170.0 with GPT-6.2-Sol high. Its branch-first status line showed the branch, model, context used and weekly quota. The local agy screens use Antigravity CLI 1.5.11 with Gemini 4 Carbon (High).

The north frames preserve the operator rig's pane sizes, including the single visible row in three agy panes. One agy quota screen still shows a background task. Email addresses and session identifiers are masked. Width, prompt glyphs, menu choices, progress lines, drafts and queue rows are retained.

The qa3 Codex 0.170.0 frames come from an independent scratch seat. They show a working turn, two and three native queued inputs, and the shortcuts overlay above a visible composer. The outer Initech tile label and rig footer are omitted.

The E7 and E8 frames show the two glyphs in the working spinner. The paired PTY taps recorded Tab on E7 and Enter on E8 under the previous submit-key selection.

The agy queue frames from qa3 show the native item above an empty composer and above a later draft. The local R6 frames capture one live two-line bracketed paste followed by Enter. Both lines appeared in the draft. The native queue rendered one item containing the first line and an ellipsis.

QA2’s qca M12 capture is the left Codex tile from its live 0.170.0 run. The harness sent a command wrapped in backticks. The four-row user turn shows the same command without those delimiters. Only the adjacent tile and Initech chrome were cropped.

The local before-tool and after-tool captures follow one short backticked send in a working Codex 0.170.0 session. While it waited for the next tool call, the native row retained the literal delimiters. The later user turn displayed the command without them.

The two QA2 agy queue captures show consecutive frames at 75 columns. The newest item has less room for its text while the keyboard hint is beside it. In the eleven-item frame, the tenth command has expanded and the new two-line item appears as one clipped first line. These are the agy tile rows from the original scratch run.

The local agy task-shelf captures show an active queue above the input box and a separate timestamped task below it, then a shortcuts footer with only a background task. An active queue footer identifies the first as a queue receipt surface.

`local-codex-weekly-warning.txt` captures a Codex 0.170.0 working turn from the private qca replay. The weekly-limit notice is right-aligned between its progress indicator and empty composer.

The six next-tool frames follow two sends to a 75-column Codex 0.170.0 pane. Each set shows the working pane before the paste, the literal draft before Enter, and the native item after Enter. Codex wrapped the heading onto two lines and clipped the long item after three lines of text. Its weekly-limit notice sits immediately below the item. The short send returned an unconfirmed receipt on the original run and appeared in the transcript five seconds later. The long send reached the transcript within the confirmation window. The scratch directory name is masked.

The agy 1.5.30 captures show the composer at 100 and 48 columns. A single 1,500-character paste shows only a numbered label (`fold`). Two adjacent pastes of 1,000 and 500 characters show one draft (`long`). One Enter produces the full user turn at 100 columns (`turn`). At 48 columns and 24 rows only the end of the message and the reply remain above the empty composer (`tail`). The captures omit account and workspace details.

The OpenCode 2.5.x fixtures at about 47 columns and 61 rows show a fresh session, a working turn, an answered turn and three unsubmitted drafts on Gemini 4 Neon. The 32-column rewrap uses the same long draft. The remaining 32×24 and 80×32 fixtures come from detached OpenCode 2.5.1 sessions on Big Pickle. They show a fresh session, literal input, a seven-line paste, a scrolled draft and a working turn. The box shows the last 8, 10 or 20 rows of a tall draft without a scroll marker. The fixtures keep the composer and footer, with names and paths masked and unrelated screen content removed.

The `auto-opencode` set covers the common OpenCode 2.5.1 launch with `--standalone --auto` at 32×24, 47×12 and 80×32. At each size the frames show the empty home box, a short draft, wrapped and scrolling text, folded pastes of one and seven lines, the commands menu, the literal draft before Enter, the working turn and the answer. At 47×12 the bottom of the home box disappears under longer drafts. The command menu covers part of the box at all three sizes.

## Grok Build

The local Grok Build 1.0.92 captures use Grok 4.7 (high) in an isolated folder. Names such as `w40h9` give the terminal width and height. The 395-character message appears on one line (`long`) or five (`five`). At nine rows, the empty working prompt and a prompt holding the unsubmitted word BLUE share a row with the border. The permission captures show a Bash approval left unanswered, including the cropped panel on short tiles. The slash picker and the literal !, @ and # drafts were captured without Enter.

The `wall` and `gap` pairs measure the right margin at 32, 47, 80 and 100 columns. A full row leaves one blank cell before the right wall. A row with just one usable cell left wraps the next two-cell character and leaves two blanks. The `smile`, `japan` and `variation` drafts use the same messages as the live wide-character checks.
