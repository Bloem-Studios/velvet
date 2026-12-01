import React, { useEffect, useRef, useState, type ReactNode } from 'react';
import {
  Captions,
  Controls,
  FullscreenButton,
  Gesture,
  MuteButton,
  PIPButton,
  PlayButton,
  SeekButton,
  Time,
  TimeSlider,
  VolumeSlider,
  CaptionButton,
  useMediaState,
} from '@vidstack/react';
import { t } from '@lingui/core/macro';

import {
  CaptionsGlyph,
  FullscreenGlyph,
  NextGlyph,
  PauseGlyph,
  PipGlyph,
  PlayGlyph,
  PreviousGlyph,
  SkipGlyph,
  VolumeGlyph,
} from './PlayerIcons';
import {
  PlayerSettingsMenu,
  type PlayerConvertControls,
  type PlayerLoopControls,
} from './PlayerSettingsMenu';
import { useCoarsePointer } from './useCoarsePointer';
import './bloemPlayer.css';

// Bloem: the player's controls, after Silo's "Cinema Glass" player (silo-server/web/src/player): a white play
// disc between frosted-glass skip discs in the middle, a thin white seek bar with scrub thumbnails, title and
// time bottom-left, utility buttons bottom-right, all over a bottom gradient. Controls hide 3 s after the last
// move while playing and never while paused. Mouse: click plays/pauses, double-click toggles fullscreen. Touch:
// a tap shows/hides the controls, a double-tap on the left or right third skips, in the middle plays/pauses.
// It replaces Vidstack's DefaultVideoLayout inside VidstackVideoPlayer; the playback engine (sessions,
// resume, VR, interactive devices) is unchanged.

/** Seconds the skip buttons and double-taps move (Silo's defaults: 10 back, 30 forward). */
export const SKIP_BACK_SECONDS = 10;
export const SKIP_FORWARD_SECONDS = 30;
/** Arrow keys move this far (upstream's seek step, kept). */
const ARROW_SEEK_SECONDS = 10;
/** Buffering shows only after this long, so a brief stall does not flash a spinner (Silo's). */
const BUFFERING_DELAY_MS = 500;
/** Below this player width the compact layout applies (smaller discs, fewer bottom buttons). */
const COMPACT_WIDTH = 640;
/** Below this player height the discs shrink further. */
const SHORT_HEIGHT = 300;

export interface BloemPlayerLayoutProps {
  title?: string;
  /** Scrub thumbnails: the VTT Velvet builds from the scene's sprite. */
  thumbnails?: React.ComponentProps<typeof TimeSlider.Thumbnail.Root>['src'];
  /** Buttons Velvet adds beside fullscreen (VR view, theater). */
  modeButtons?: ReactNode;
  /** The version picker, beside settings. */
  versionButton?: ReactNode;
  loop?: PlayerLoopControls;
  convert?: PlayerConvertControls;
  onPrevious?: () => void;
  onNext?: () => void;
}

const utilityButton =
  'bloem-utility relative flex h-10 w-10 items-center justify-center rounded-full text-white/80 transition-colors hover:bg-white/10 hover:text-white focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60 data-[active]:text-white';

const useDelayed = (value: boolean, delayMs: number) => {
  const [delayed, setDelayed] = useState(false);
  useEffect(() => {
    if (!value) {
      setDelayed(false);
      return;
    }
    const timer = setTimeout(() => setDelayed(true), delayMs);
    return () => clearTimeout(timer);
  }, [value, delayMs]);
  return delayed;
};

const useSize = () => {
  const ref = useRef<HTMLDivElement | null>(null);
  const [size, setSize] = useState({ width: 0, height: 0 });
  useEffect(() => {
    const element = ref.current;
    if (!element || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(([entry]) =>
      setSize({ width: entry.contentRect.width, height: entry.contentRect.height })
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return [ref, size] as const;
};

const SeekBar: React.FC<{ thumbnails?: BloemPlayerLayoutProps['thumbnails'] }> = ({
  thumbnails,
}) => (
  <TimeSlider.Root
    keyStep={ARROW_SEEK_SECONDS}

    className="bloem-seek group/seek relative flex h-11 w-full cursor-pointer touch-none select-none items-center outline-none"
    aria-label={t`Seek`}
  >
    <TimeSlider.Chapters className="relative flex h-full w-full items-center">
      {(cues, forwardRef) =>
        cues.map((cue) => (
          <div
            key={cue.startTime}
            ref={forwardRef}
            className="relative me-0.5 flex h-full w-full items-center last:me-0"
          >
            <TimeSlider.Track className="bloem-seek-track relative w-full rounded-full bg-white/15">
              <TimeSlider.TrackFill className="absolute inset-y-0 start-0 w-[var(--chapter-fill)] rounded-full bg-white shadow-[0_0_10px_rgba(255,255,255,0.35)] will-change-[width]" />
              <TimeSlider.Progress className="absolute inset-y-0 start-0 w-[var(--chapter-progress)] rounded-full bg-white/30 will-change-[width]" />
            </TimeSlider.Track>
          </div>
        ))
      }
    </TimeSlider.Chapters>
    <TimeSlider.Thumb className="bloem-seek-thumb absolute start-[var(--slider-fill)] top-1/2 z-10 h-3.5 w-3.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-white shadow" />
    <TimeSlider.Preview
      offset={6}
      className="pointer-events-none absolute flex flex-col items-center gap-1 opacity-0 transition-opacity duration-150 data-[visible]:opacity-100"
    >
      {thumbnails ? (
        <TimeSlider.Thumbnail.Root
          src={thumbnails}
          className="block h-[var(--thumbnail-height)] max-h-40 w-[var(--thumbnail-width)] max-w-[16rem] overflow-hidden rounded-md bg-black ring-1 ring-white/20"
        >
          <TimeSlider.Thumbnail.Img />
        </TimeSlider.Thumbnail.Root>
      ) : null}
      <TimeSlider.ChapterTitle className="max-w-[16rem] truncate text-xs text-white/80" />
      <TimeSlider.Value className="rounded bg-neutral-900/95 px-1.5 py-0.5 font-mono text-[11px] tabular-nums text-white" />
    </TimeSlider.Preview>
  </TimeSlider.Root>
);

const VolumeControl: React.FC = () => {
  const muted = useMediaState('muted');
  const volume = useMediaState('volume');
  const level = muted || volume === 0 ? 'muted' : volume < 0.5 ? 'low' : 'high';
  return (
    <div className="group/volume flex items-center">
      <MuteButton className={utilityButton} aria-label={muted ? t`Unmute` : t`Mute`}>
        <VolumeGlyph level={level} className="h-[18px] w-[18px]" />
      </MuteButton>
      <VolumeSlider.Root
        className="relative ms-1 flex h-10 w-24 cursor-pointer touch-none select-none items-center"
        aria-label={t`Volume`}
      >
        <VolumeSlider.Track className="relative h-[3px] w-full rounded-full bg-white/20">
          <VolumeSlider.TrackFill className="absolute inset-y-0 start-0 w-[var(--slider-fill)] rounded-full bg-white" />
        </VolumeSlider.Track>
        <VolumeSlider.Thumb className="absolute start-[var(--slider-fill)] top-1/2 h-3 w-3 -translate-x-1/2 -translate-y-1/2 rounded-full bg-white opacity-0 transition-opacity group-hover/volume:opacity-100 data-[dragging]:opacity-100" />
      </VolumeSlider.Root>
    </div>
  );
};

export const BloemPlayerLayout: React.FC<BloemPlayerLayoutProps> = ({
  title,
  thumbnails,
  modeButtons,
  versionButton,
  loop,
  convert,
  onPrevious,
  onNext,
}) => {
  const coarse = useCoarsePointer();
  const [rootRef, { width, height }] = useSize();
  const compact = coarse || (width > 0 && width < COMPACT_WIDTH);
  // A short player (a phone in portrait, the mini player) gets the smallest discs, so the middle
  // cluster clears the seek bar.
  const short = height > 0 && height < SHORT_HEIGHT;
  const paused = useMediaState('paused');
  const waiting = useMediaState('waiting');
  const started = useMediaState('started');
  const controlsVisible = useMediaState('controlsVisible');
  const duration = useMediaState('duration');
  const hasCaptions = useMediaState('hasCaptions');
  const canPip = useMediaState('canPictureInPicture');
  const canFullscreen = useMediaState('canFullscreen');
  const fullscreen = useMediaState('fullscreen');
  const buffering = useDelayed(waiting && started, BUFFERING_DELAY_MS);
  const disc = short ? 'h-10 w-10' : compact ? 'h-12 w-12' : 'h-14 w-14';
  const playDisc = short ? 'h-12 w-12' : compact ? 'h-16 w-16' : 'h-20 w-20';
  const playGlyph = short ? 'h-5 w-5' : compact ? 'h-7 w-7' : 'h-9 w-9';
  const skipGlyph = short ? 'h-5 w-5' : compact ? 'h-6 w-6' : 'h-7 w-7';
  const stepDisc = short ? 'h-9 w-9' : compact ? 'h-10 w-10' : 'h-11 w-11';
  const glass =
    'bloem-disc-glass flex items-center justify-center rounded-full text-white focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/70';

  return (
    <div
      ref={rootRef}
      className="bloem-player pointer-events-none absolute inset-0 z-[2] select-none text-white"
      data-compact={compact || undefined}
    >
      <Captions className="vds-captions bloem-captions" />

      {/* Gestures sit under the controls. */}
      {coarse ? (
        <>
          <Gesture
            className="pointer-events-auto absolute inset-0"
            event="pointerup"
            action="toggle:controls"
          />
          <Gesture
            className="pointer-events-auto absolute inset-y-0 start-0 z-[1] w-1/3"
            event="dblpointerup"
            action={`seek:-${SKIP_BACK_SECONDS}`}
          />
          <Gesture
            className="pointer-events-auto absolute inset-y-0 start-1/3 z-[1] w-1/3"
            event="dblpointerup"
            action="toggle:paused"
          />
          <Gesture
            className="pointer-events-auto absolute inset-y-0 end-0 z-[1] w-1/3"
            event="dblpointerup"
            action={`seek:${SKIP_FORWARD_SECONDS}`}
          />
        </>
      ) : (
        <>
          <Gesture
            className={`pointer-events-auto absolute inset-0 ${controlsVisible || paused ? '' : 'cursor-none'}`}
            event="pointerup"
            action="toggle:paused"
          />
          <Gesture
            className="pointer-events-auto absolute inset-0"
            event="dblpointerup"
            action="toggle:fullscreen"
          />
        </>
      )}

      {buffering ? (
        <div
          role="status"
          aria-label={t`Buffering`}
          className="absolute inset-0 z-[3] flex items-center justify-center"
        >
          <span className="h-10 w-10 animate-spin rounded-full border-2 border-white/20 border-t-white motion-reduce:animate-none" />
        </div>
      ) : null}

      <Controls.Root
        hideOnMouseLeave
        hideDelay={3000}
        className="group/controls absolute inset-0 z-[4] flex flex-col justify-between opacity-0 transition-opacity duration-300 data-[visible]:opacity-100"
      >
        <div
          aria-hidden="true"
          className="bloem-player-scrim pointer-events-none absolute inset-0"
        />
        <div
          aria-hidden="true"
          className="bloem-player-hud pointer-events-none absolute inset-x-0 bottom-0 h-40"
        />

        {/* Middle: previous, skip back, play, skip forward, next. */}
        <div className="pointer-events-none absolute inset-0 flex items-center justify-center">
          <div
            className={`flex items-center ${short ? 'gap-3 -translate-y-3' : 'gap-4 sm:gap-6'} [&>*]:pointer-events-none group-data-[visible]/controls:[&>*]:pointer-events-auto`}
          >
            {onPrevious ? (
              <button
                type="button"
                aria-label={t`Previous scene`}
                onClick={onPrevious}
                className={`${glass} ${stepDisc}`}
              >
                <PreviousGlyph className="h-5 w-5" />
              </button>
            ) : null}
            <SeekButton
              seconds={-SKIP_BACK_SECONDS}
              aria-label={t`Back ${SKIP_BACK_SECONDS} seconds`}
              className={`${glass} ${disc}`}
            >
              <SkipGlyph seconds={SKIP_BACK_SECONDS} className={skipGlyph} />
            </SeekButton>
            <PlayButton
              aria-label={paused ? t`Play` : t`Pause`}
              className={`bloem-disc-primary flex items-center justify-center rounded-full focus-visible:outline-none focus-visible:ring-4 focus-visible:ring-white/40 ${playDisc}`}
            >
              {paused ? (
                <PlayGlyph className={`ms-1 ${playGlyph}`} />
              ) : (
                <PauseGlyph className={playGlyph} />
              )}
            </PlayButton>
            <SeekButton
              seconds={SKIP_FORWARD_SECONDS}
              aria-label={t`Forward ${SKIP_FORWARD_SECONDS} seconds`}
              className={`${glass} ${disc}`}
            >
              <SkipGlyph seconds={SKIP_FORWARD_SECONDS} forward className={skipGlyph} />
            </SeekButton>
            {onNext ? (
              <button
                type="button"
                aria-label={t`Next scene`}
                onClick={onNext}
                className={`${glass} ${stepDisc}`}
              >
                <NextGlyph className="h-5 w-5" />
              </button>
            ) : null}
          </div>
        </div>

        <div className="pointer-events-none relative mt-auto px-3 pb-[max(0.5rem,env(safe-area-inset-bottom))] sm:px-5 [&_*]:pointer-events-none group-data-[visible]/controls:[&_*]:pointer-events-auto">
          {duration > 0 ? <SeekBar thumbnails={thumbnails} /> : null}
          <div className="flex items-center gap-2">
            <div className="min-w-0 flex-1">
              {title ? (
                <p className="truncate text-[15px] font-semibold leading-tight text-white">
                  {title}
                </p>
              ) : null}
              {duration > 0 ? (
                <p className="flex items-center gap-1 font-mono text-[11px] tabular-nums text-white/60">
                  <Time type="current" className="inline" />
                  <span aria-hidden="true">/</span>
                  <Time type="duration" className="inline" />
                </p>
              ) : null}
            </div>
            <div className="flex shrink-0 items-center gap-0.5">
              {coarse ? null : <VolumeControl />}
              {!compact ? <span aria-hidden="true" className="mx-1 h-5 w-px bg-white/15" /> : null}
              {hasCaptions ? (
                <CaptionButton className={utilityButton} aria-label={t`Captions`}>
                  <CaptionsGlyph className="h-[18px] w-[18px]" />
                </CaptionButton>
              ) : null}
              <PlayerSettingsMenu loop={loop} convert={convert} buttonClassName={utilityButton} />
              {versionButton ? (
                <span className="bloem-slot flex items-center">{versionButton}</span>
              ) : null}
              {modeButtons ? (
                <span className="bloem-slot flex items-center">{modeButtons}</span>
              ) : null}
              {canPip && !compact ? (
                <PIPButton className={utilityButton} aria-label={t`Picture in picture`}>
                  <PipGlyph className="h-[18px] w-[18px]" />
                </PIPButton>
              ) : null}
              {canFullscreen ? (
                <FullscreenButton
                  className={utilityButton}
                  aria-label={fullscreen ? t`Exit fullscreen` : t`Fullscreen`}
                >
                  <FullscreenGlyph active={fullscreen} className="h-[18px] w-[18px]" />
                </FullscreenButton>
              ) : null}
            </div>
          </div>
        </div>
      </Controls.Root>
    </div>
  );
};

export default BloemPlayerLayout;
