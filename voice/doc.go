// Package voice speaks into and listens to the live audio of X Spaces over
// WebRTC. It is the voice half of twitg0's Spaces support (twifork's
// spaces.py: SpaceVoiceSession, Spaces.speak, host and listen); everything
// else, the Janus signalling included, is in the root package, and this
// package drives its exported API ([twitg0.Spaces], [twitg0.JanusClient]).
// It is a package of its own because pion/webrtc is a heavy dependency that
// callers of the HTTP side should not have to build.
//
// # Audio input and output
//
// twifork feeds aiortc a file or a device (MediaPlayer, MediaRecorder,
// which run ffmpeg), and its tracks are Python objects yielding PCM frames.
// This package bundles no codec and no ffmpeg (no cgo): speaking takes any
// [webrtc.TrackLocal], and listening hands the room's audio over as
// [*webrtc.TrackRemote] through [SessionParams.OnTrack]. What flows is
// Opus RTP, 48 kHz stereo, on both sides. Getting audio into Opus (an Ogg
// file with pion's oggreader as in the example, or an encoder of your
// choice) and out of it (writing the packets to an Ogg file with pion's
// oggwriter, or decoding them) is up to the caller.
//
// Unlike aiortc, pion paces what it sends by the timestamps of the samples
// written to a [webrtc.TrackLocalStaticSample], so a source that is written
// at real-time speed plays at real-time speed; one that is written faster
// than that plays faster, just as with aiortc.
//
// # Connectivity
//
// Connections are direct by default (host candidates, no TURN): X's TURN
// server drops the connection after about a minute. Pass ICE servers to
// change that. The media is UDP; a firewall that only lets HTTPS out needs
// TURN.
//
// Nothing here has been run against X's servers: it is tested against an
// in-process stand-in for the Janus gateway, with a pion peer connection as
// the SFU.
package voice
