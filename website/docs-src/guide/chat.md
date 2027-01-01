# Chat Interface

The main interface for interacting with AI models.

## Message Area

The central area displays your conversation with the AI:

- **User messages**: Your messages appear on the right
- **AI responses**: AI responses appear on the left
- **System messages**: Status updates and notifications

### Message Features

Each message supports:
- Markdown rendering (headers, lists, links)
- Code syntax highlighting
- LaTeX math equations
- Copy to clipboard
- Regenerate response

## Input Area

### Text Input
Type your message in the input field at the bottom. Press **Enter** to send or **Shift+Enter** for a new line.

For a long message, click the arrows in the corner of the message box. It opens into a large page where **Enter** starts a new line and **Cmd+Enter** (**Ctrl+Enter** on Windows and Linux) sends. Sending, clicking the arrows again or pressing **Esc** closes it.

### Model Selection
Click the model dropdown to switch between models mid-conversation.

### Tool Selection
Select which tools the AI can use:
- **Auto**: AI decides which tools to use
- **Manual**: You select specific tools
- **All**: All tools enabled
- **None**: No tools

### Attachments
Click the attachment button or drag files to attach:
- Images (PNG, JPG, GIF, WebP)
- Documents (PDF, TXT)
- Code files

## Response Controls

While the AI is responding:
- **Stop**: Cancel the current generation

After a response:
- **Copy**: Copy the response text
- **Regenerate**: Get a new response
- **Edit**: Edit your message and regenerate
- **Delete**: Remove a message

Regenerating or editing keeps what was there before. The message then shows **‹ 2/2 ›**: press the arrows to go back to an earlier version and on again.

## Code Blocks

Code blocks have special features:
- Syntax highlighting for 100+ languages
- Copy button
- Line numbers (optional)
- Word wrap (optional)

## Artifacts

When the AI creates artifacts (HTML, React, SVG):
- Preview appears in a side panel
- Click to expand full-screen
- Download or copy the code

See [Artifacts](/features/artifacts) for details.

## Streaming

Responses stream in real-time by default. You can disable streaming in [Chat Settings](/settings/chat) to show complete responses.

## Context Length

Each model has a context limit. The context indicator shows:
- Current usage
- Maximum context
- Warning when approaching limit

When context is full, older messages may be summarized or truncated.

## Message History

Scroll up to view previous messages. Messages are automatically saved to the thread.

### Search
Use **Cmd/Ctrl+F** to search within the current thread.

## Tips

1. **Be specific**: Clear questions get better answers
2. **Use context**: Reference previous messages
3. **Try different models**: Each model has strengths
4. **Use tools**: Enable tools for complex tasks
5. **Iterate**: Refine responses by asking follow-ups
