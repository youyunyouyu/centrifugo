package survey

import (
	"context"
	"fmt"
	"sync"

	"github.com/centrifugal/centrifugo/v6/internal/apiproto"

	"github.com/centrifugal/centrifuge"
	"github.com/gobwas/glob"
	"google.golang.org/protobuf/proto"
)

// Handler can handle survey.
type Handler func(node *centrifuge.Node, data []byte) centrifuge.SurveyReply

// ChannelProvider provides additional channel subscription statistics to be
// merged into the Admin API "channels" survey (e.g. raw device command
// channels). Providers are registered via Caller.AddChannelProvider.
type ChannelProvider interface {
	Channels() map[string]uint32
}

type Caller struct {
	node     *centrifuge.Node
	handlers map[string]Handler

	providersMu sync.RWMutex
	providers   []ChannelProvider
}

func NewCaller(node *centrifuge.Node) *Caller {
	c := &Caller{
		node:     node,
		handlers: make(map[string]Handler),
	}
	c.handlers["channels"] = c.respondChannelsSurvey
	c.node.OnSurvey(func(event centrifuge.SurveyEvent, cb centrifuge.SurveyCallback) {
		h, ok := c.handlers[event.Op]
		if !ok {
			cb(centrifuge.SurveyReply{Code: MethodNotFound})
			return
		}
		cb(h(c.node, event.Data))
	})
	return c
}

// AddChannelProvider registers an additional channel statistics provider.
// The provider is consulted on every channels survey reply to merge in extra
// subscriptions (for example, raw device command channels). A nil provider
// is silently ignored.
func (c *Caller) AddChannelProvider(provider ChannelProvider) {
	if provider == nil {
		return
	}
	c.providersMu.Lock()
	defer c.providersMu.Unlock()
	c.providers = append(c.providers, provider)
}

const (
	InternalError  uint32 = 1
	InvalidRequest uint32 = 2
	MethodNotFound uint32 = 3
)

func (c *Caller) Channels(ctx context.Context, cmd *apiproto.ChannelsRequest) (map[string]*apiproto.ChannelInfo, error) {
	return surveyChannels(ctx, c.node, cmd)
}

func surveyChannels(ctx context.Context, node *centrifuge.Node, cmd *apiproto.ChannelsRequest) (map[string]*apiproto.ChannelInfo, error) {
	if cmd.Pattern != "" {
		// Nodes reply with InvalidRequest code to a pattern which does not compile,
		// check it here to return bad request instead of an internal error.
		if _, err := glob.Compile(cmd.Pattern); err != nil {
			return nil, centrifuge.ErrorBadRequest
		}
	}
	req, _ := proto.Marshal(cmd)
	results, err := node.Survey(ctx, "channels", req, "")
	if err != nil {
		return nil, err
	}
	channels := map[string]*apiproto.ChannelInfo{}
	for nodeID, result := range results {
		if result.Code > 0 {
			return nil, fmt.Errorf("non-zero code from node %s: %d", nodeID, result.Code)
		}
		var nodeChannels apiproto.ChannelsResult
		err := proto.Unmarshal(result.Data, &nodeChannels)
		if err != nil {
			return nil, fmt.Errorf("error unmarshalling data from node %s: %w", nodeID, err)
		}
		for ch, chInfo := range nodeChannels.Channels {
			info, ok := channels[ch]
			if !ok {
				channels[ch] = &apiproto.ChannelInfo{NumClients: chInfo.NumClients}
			} else {
				info.NumClients += chInfo.NumClients
				channels[ch] = info
			}
		}
	}
	return channels, nil
}

func (c *Caller) respondChannelsSurvey(node *centrifuge.Node, params []byte) centrifuge.SurveyReply {
	var req apiproto.ChannelsRequest
	err := proto.Unmarshal(params, &req)
	if err != nil {
		return centrifuge.SurveyReply{Code: InvalidRequest}
	}
	var g *glob.Pattern
	if req.Pattern != "" {
		var err error
		g, err = glob.Compile(req.Pattern)
		if err != nil {
			return centrifuge.SurveyReply{Code: InvalidRequest}
		}
	}

	channelsMap := make(map[string]*apiproto.ChannelInfo)

	// 1. Regular client channel subscriptions from the node hub.
	for _, ch := range node.Hub().Channels() {
		if g != nil && !g.Match(ch) {
			continue
		}
		if numSubscribers := node.Hub().NumSubscribers(ch); numSubscribers > 0 {
			channelsMap[ch] = &apiproto.ChannelInfo{
				NumClients: uint32(numSubscribers),
			}
		}
	}

	// 2. Merge extension-provided channel statistics (for example raw device
	// command channels). Multiple providers may contribute counts for the same
	// logical channel, so we add them up.
	c.providersMu.RLock()
	providers := append([]ChannelProvider(nil), c.providers...)
	c.providersMu.RUnlock()

	for _, provider := range providers {
		for ch, count := range provider.Channels() {
			if count == 0 {
				continue
			}
			if g != nil && !g.Match(ch) {
				continue
			}
			info, ok := channelsMap[ch]
			if !ok {
				info = &apiproto.ChannelInfo{}
				channelsMap[ch] = info
			}
			info.NumClients += count
		}
	}

	data, err := proto.Marshal(&apiproto.ChannelsResult{Channels: channelsMap})
	if err != nil {
		return centrifuge.SurveyReply{Code: InternalError}
	}
	return centrifuge.SurveyReply{Data: data}
}
