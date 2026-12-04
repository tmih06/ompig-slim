package codingagent

import (
	"encoding/base64"
	"errors"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/imageprocessing"
)

type fileMentionContext struct {
	message agent.AgentMessage
	images  []ai.ImageContent
}

func prepareFileMentions(read fileMentionRead, autoResize bool, options *ai.ModelImageResizeOptions) *fileMentionContext {
	if len(read.rows) == 0 {
		return nil
	}
	mentions := &fileMentionContext{images: make([]ai.ImageContent, 0, len(read.images))}
	for _, image := range read.images {
		row := &read.rows[image.row]
		data, mime, hint, err := imageprocessing.ProcessMentionImage(image.data, image.mime, autoResize, options)
		switch {
		case errors.Is(err, imageprocessing.ErrImageTooLarge):
			row.skipImage("image exceeds model input limits")
		case err != nil:
			row.skipImage("image processing failed")
		default:
			row.ImageAttached = true
			row.Content = "(image attached to the prompt)"
			if hint != "" {
				row.Content += "\n" + hint
			}
			mentions.images = append(mentions.images, ai.ImageContent{Data: base64.StdEncoding.EncodeToString(data), MimeType: mime})
		}
	}
	mentions.message = FileMentionsMessage(read.rows)
	return mentions
}

func mentionsNeedNetwork(paths []string) bool {
	for _, path := range paths {
		if isFileMentionURL(path) {
			return true
		}
	}
	return false
}

// The user message and its mention card share one batch, including in the one-at-a-time queues.
func promptMessages(content ai.UserContentBlocks, mentions *fileMentionContext) []agent.AgentMessage {
	if mentions != nil {
		for _, image := range mentions.images {
			content = append(content, image)
		}
	}
	user := agent.AgentMessage{User: &agent.UserMessage{
		Role:      agent.RoleUser,
		Content:   content,
		Timestamp: time.Now().UnixMilli(),
	}}
	if mentions == nil {
		return []agent.AgentMessage{user}
	}
	return []agent.AgentMessage{user, mentions.message}
}
