package audio

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"

	"github.com/Eyevinn/mp4ff/mp4"
)

// CanConvert reports whether WriteALAC is for this kind of file: WAV and AIFF, which Apple
// Music doesn't take from the app, and which can't carry all tags.
func CanConvert(codec string, channels int) bool {
	return (codec == "WAV" || codec == "AIFF") && channels <= 2
}

// WriteALAC writes the audio of a WAV or AIFF file to dst, as ALAC in an M4A file without tags.
// It returns ErrUnsupported for a file that it can't convert, and then dst is unusable.
//
// Every sample stays as it is, up to 24 bits. Only what no player can use is lost of samples
// with 32 bits or floating point: the bits below that, and what is louder than the maximum.
// The result is decoded again, so that a mistake in here can't damage a song.
func WriteALAC(ctx context.Context, dst *os.File, from string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("convert the file: %v", r)
		}
	}()
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	opened, err := open(src)
	if err != nil {
		return err
	}
	d, ok := opened.(*pcmDecoder)
	if !ok || d.format.Channels < 1 || d.format.Channels > 2 || d.format.SampleRate < 1 {
		return ErrUnsupported
	}
	depth := 24
	if d.bytes <= 2 {
		depth = 16
	}

	// The tables come before the audio, but are only known after it.
	packets, err := os.CreateTemp("", "leaks-manager-*.alac")
	if err != nil {
		return err
	}
	defer os.Remove(packets.Name())
	defer packets.Close()
	sizes, frames, sum, err := encodePackets(ctx, packets, d, depth)
	if err != nil {
		return err
	}
	if _, err := packets.Seek(0, io.SeekStart); err != nil {
		return err
	}
	out := bufio.NewWriterSize(dst, 1<<20)
	if err := writeM4AHeader(out, sizes, frames, d.format.SampleRate, d.format.Channels, depth); err != nil {
		return err
	}
	if _, err := io.Copy(out, packets); err != nil {
		return err
	}
	if err := out.Flush(); err != nil {
		return err
	}
	got, err := hashFile(ctx, dst.Name(), frames)
	if err != nil {
		return fmt.Errorf("check the converted file: %w", err)
	}
	if got != sum {
		return errors.New("the converted file doesn't sound like the original")
	}
	return nil
}

// encodePackets returns the size of each packet, and the hash of the samples that are in them.
func encodePackets(ctx context.Context, dst io.Writer, d *pcmDecoder, depth int) (sizes []uint32, frames int, hash string, err error) {
	channels := d.format.Channels
	out := bufio.NewWriterSize(dst, 1<<20)
	encoder, sum := newALACEncoder(channels, depth), newSampleHash(d.format)
	read := make([]float32, alacFrames*channels)
	samples := make([]int32, len(read))
	limit := float64(int(1) << (depth - 1))
	for {
		n := 0
		for n < alacFrames && err == nil {
			var more int
			more, err = d.Read(read[n*channels:])
			n += more
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, 0, "", err
		}
		if n > 0 {
			for i, v := range read[:n*channels] {
				whole := math.RoundToEven(float64(v) * limit)
				if math.IsNaN(whole) {
					whole = 0
				}
				samples[i] = int32(min(max(whole, -limit), limit-1))
				read[i] = float32(float64(samples[i]) / limit)
			}
			sum.add(read[:n*channels])
			packet := encoder.packet(samples[:n*channels])
			if _, err := out.Write(packet); err != nil {
				return nil, 0, "", err
			}
			sizes = append(sizes, uint32(len(packet)))
			frames += n
		}
		if err != nil {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, 0, "", err
		}
	}
	if frames == 0 {
		return nil, 0, "", errors.New("the file has no audio")
	}
	return sizes, frames, sum.String(), out.Flush()
}

// writeM4AHeader writes everything that comes before the packets.
func writeM4AHeader(w io.Writer, sizes []uint32, frames, rate, channels, depth int) error {
	const packetsPerChunk = 8
	var total uint64
	var chunks []uint32 // from the first packet on
	largest := uint32(0)
	for i, size := range sizes {
		if i%packetsPerChunk == 0 {
			chunks = append(chunks, uint32(total))
		}
		total += uint64(size)
		largest = max(largest, size)
	}
	if total > math.MaxUint32/2 || frames > math.MaxUint32 {
		return ErrTooLong
	}

	moov, mvhd, trak := mp4.NewMoovBox(), mp4.CreateMvhd(), mp4.CreateEmptyTrak(1, uint32(rate), "audio", "und")
	mvhd.Timescale, mvhd.Duration, mvhd.NextTrackID = uint32(rate), uint64(frames), 2
	moov.AddChild(mvhd)
	moov.AddChild(trak)
	init := mp4.NewMP4Init()
	init.AddChild(mp4.NewFtyp("M4A ", 0, []string{"M4A ", "mp42", "isom"}))
	init.AddChild(moov)
	trak.Tkhd.Duration, trak.Mdia.Mdhd.Duration = uint64(frames), uint64(frames)

	stbl := trak.Mdia.Minf.Stbl
	// The box has 16 bits for the rate. Players take it from the inner one.
	outerRate := uint16(0)
	if rate <= math.MaxUint16 {
		outerRate = uint16(rate)
	}
	stbl.Stsd.AddChild(mp4.CreateAudioSampleEntryBox("alac", uint16(channels), uint16(depth), outerRate, &mp4.AlacBox{
		FrameLength: alacFrames, BitDepth: byte(depth), Pb: alacPb, Mb: alacMb, Kb: alacKb, NumChannels: byte(channels), MaxRun: 255,
		MaxFrameBytes: largest, AvgBitRate: uint32(total * 8 * uint64(rate) / uint64(frames)), SampleRate: uint32(rate)}))
	last := uint32((frames-1)%alacFrames + 1)
	if n := uint32(len(sizes) - 1); n > 0 {
		stbl.Stts.SampleCount, stbl.Stts.SampleTimeDelta = []uint32{n}, []uint32{alacFrames}
	}
	stbl.Stts.SampleCount, stbl.Stts.SampleTimeDelta = append(stbl.Stts.SampleCount, 1), append(stbl.Stts.SampleTimeDelta, last)
	stbl.Stsz.SampleNumber, stbl.Stsz.SampleSize = uint32(len(sizes)), sizes
	full, rest := len(sizes)/packetsPerChunk, len(sizes)%packetsPerChunk
	var err error
	if full > 0 {
		err = stbl.Stsc.AddEntry(1, packetsPerChunk, 1)
	}
	if rest > 0 {
		err = cmp.Or(err, stbl.Stsc.AddEntry(uint32(full+1), uint32(rest), 1))
	}
	if err != nil {
		return err
	}
	stbl.Stco.ChunkOffset = chunks
	start := uint32(init.Size()) + 8
	for i := range chunks {
		chunks[i] += start
	}
	if err := init.Encode(w); err != nil {
		return err
	}
	size := uint32(total) + 8
	_, err = w.Write([]byte{byte(size >> 24), byte(size >> 16), byte(size >> 8), byte(size), 'm', 'd', 'a', 't'})
	return err
}
