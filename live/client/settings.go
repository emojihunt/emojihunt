package client

import (
	"time"

	"github.com/emojihunt/emojihunt/huntyet"
	"github.com/emojihunt/emojihunt/state"
)

type SettingsMessage struct {
	HuntName        string `json:"hunt_name"`
	HuntURL         string `json:"hunt_url"`
	HuntCredentials string `json:"hunt_credentials"`
	LogisticsURL    string `json:"logistics_url"`

	DiscordGuild string     `json:"discord_guild"`
	NextHunt     *time.Time `json:"next_hunt"`

	VoiceRooms map[string]string `json:"voice_rooms"`
}

func (c *Client) ComputeMeta(discovery state.DiscoveryConfig) SettingsMessage {
	nextHunt, _ := huntyet.NextHunt(time.Now())
	return SettingsMessage{
		HuntName:        discovery.HuntName,
		HuntURL:         discovery.HuntURL,
		HuntCredentials: discovery.HuntCredentials,
		LogisticsURL:    discovery.LogisticsURL,

		DiscordGuild: c.discord.Guild.ID,
		NextHunt:     nextHunt,

		VoiceRooms: c.discord.ListVoiceChannels(),
	}
}

func (m SettingsMessage) EventType() state.EventType {
	return state.EventTypeSettings
}
