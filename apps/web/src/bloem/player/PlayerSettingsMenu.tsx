import React, { useEffect, useId, useRef, useState } from 'react';
import {
  useAudioOptions,
  useCaptionOptions,
  useMediaRemote,
  usePlaybackRateOptions,
  useVideoQualityOptions,
} from '@vidstack/react';
import { t } from '@lingui/core/macro';

import type { DirectPlayFailureReason } from '../../platform/velvet/browserPlayback';
import { CheckGlyph, ChevronGlyph, SettingsGlyph } from './PlayerIcons';
import { useCoarsePointer } from './useCoarsePointer';

// Bloem: the player's one settings menu, as Silo's: a dark glass panel above the button on desktop, a bottom
// sheet on touch. Pages: Speed, Quality, Audio, Captions, A-B loop and Play converted (Velvet's own items).

export interface PlayerLoopControls {
  start: number | null;
  end: number | null;
  onSetStart: () => void;
  onSetEnd: () => void;
  onClear: () => void;
  /** Saves the range as a clip; offered only while a range is set. */
  onSave?: () => void;
}

export interface PlayerConvertControls {
  onPlayConverted: (reason: DirectPlayFailureReason) => void;
  colorFix?: boolean;
}

type Page = 'root' | 'speed' | 'quality' | 'audio' | 'captions' | 'loop' | 'convert';

const formatLoopTime = (value: number | null) => {
  if (value == null || Number.isNaN(value)) return '—';
  const total = Math.max(0, Math.floor(value));
  return `${Math.floor(total / 60)}:${String(total % 60).padStart(2, '0')}`;
};

const rowClass =
  'flex min-h-11 w-full items-center justify-between gap-3 rounded-md px-3 text-start text-sm text-white/90 hover:bg-white/10 focus-visible:bg-white/10 focus-visible:outline-none disabled:opacity-40';

interface Option {
  label: string;
  value: string;
  selected: boolean;
  select: () => void;
}

const OptionList: React.FC<{ options: Option[]; onPicked: () => void }> = ({
  options,
  onPicked,
}) => (
  <div role="radiogroup">
    {options.map((option) => (
      <button
        key={option.value}
        type="button"
        role="radio"
        aria-checked={option.selected}
        className={rowClass}
        onClick={() => {
          option.select();
          onPicked();
        }}
      >
        <span className="truncate">{option.label}</span>
        {option.selected ? (
          <span className="flex h-5 w-5 items-center justify-center rounded-full bg-white text-black">
            <CheckGlyph className="h-3 w-3" />
          </span>
        ) : null}
      </button>
    ))}
  </div>
);

export const PlayerSettingsMenu: React.FC<{
  loop?: PlayerLoopControls;
  convert?: PlayerConvertControls;
  buttonClassName: string;
}> = ({ loop, convert, buttonClassName }) => {
  const [open, setOpen] = useState(false);
  const [page, setPage] = useState<Page>('root');
  const remote = useMediaRemote();
  const coarse = useCoarsePointer();
  const panelId = useId();
  const container = useRef<HTMLDivElement | null>(null);
  const speed = usePlaybackRateOptions({ normalLabel: t`Normal` });
  const quality = useVideoQualityOptions({ auto: t`Auto`, sort: 'descending' });
  const audio = useAudioOptions();
  const captions = useCaptionOptions({ off: t`Off` });

  // The controls stay up while the menu is open.
  useEffect(() => {
    if (!open) return;
    remote.pauseControls();
    return () => remote.resumeControls();
  }, [open, remote]);
  useEffect(() => {
    if (!open) return;
    const onPointer = (event: PointerEvent) => {
      if (!container.current?.contains(event.target as Node)) setOpen(false);
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.stopPropagation();
        setOpen(false);
      }
    };
    document.addEventListener('pointerdown', onPointer, true);
    document.addEventListener('keydown', onKey, true);
    return () => {
      document.removeEventListener('pointerdown', onPointer, true);
      document.removeEventListener('keydown', onKey, true);
    };
  }, [open]);

  const close = () => setOpen(false);
  const toggle = () => {
    setPage('root');
    setOpen((value) => !value);
  };
  const selectedLabel = (options: Option[]) =>
    options.find((option) => option.selected)?.label ?? '';
  const pageTitle: Record<Page, string> = {
    root: t`Settings`,
    speed: t`Speed`,
    quality: t`Quality`,
    audio: t`Audio`,
    captions: t`Captions`,
    loop: t`A-B loop`,
    convert: t`Play converted`,
  };
  const hasLoop = loop ? loop.start != null && loop.end != null && loop.end > loop.start : false;

  const rootRows: { page: Page; hint: string; show: boolean }[] = [
    { page: 'speed', hint: selectedLabel(speed), show: speed.length > 1 },
    {
      page: 'quality',
      hint: selectedLabel(quality),
      show: !quality.disabled && quality.length > 1,
    },
    { page: 'audio', hint: selectedLabel(audio), show: audio.length > 1 },
    { page: 'captions', hint: selectedLabel(captions), show: captions.length > 1 },
    {
      page: 'loop',
      hint: hasLoop ? `${formatLoopTime(loop!.start)}–${formatLoopTime(loop!.end)}` : '',
      show: Boolean(loop),
    },
    { page: 'convert', hint: '', show: Boolean(convert) },
  ];

  const body =
    page === 'root' ? (
      rootRows
        .filter((row) => row.show)
        .map((row) => (
          <button
            key={row.page}
            type="button"
            className={rowClass}
            onClick={() => setPage(row.page)}
          >
            <span>{pageTitle[row.page]}</span>
            <span className="flex items-center gap-1 text-white/50">
              <span className="max-w-32 truncate">{row.hint}</span>
              <ChevronGlyph className="h-4 w-4" />
            </span>
          </button>
        ))
    ) : page === 'speed' ? (
      <OptionList options={speed} onPicked={close} />
    ) : page === 'quality' ? (
      <OptionList options={quality} onPicked={close} />
    ) : page === 'audio' ? (
      <OptionList options={audio} onPicked={close} />
    ) : page === 'captions' ? (
      <OptionList options={captions} onPicked={close} />
    ) : page === 'loop' && loop ? (
      <div className="flex flex-col gap-2 px-3 pb-2 text-sm text-white/90">
        <p className="text-xs text-white/55">
          {t`A:`} {formatLoopTime(loop.start)} {t`· B:`} {formatLoopTime(loop.end)}
        </p>
        <div className="flex gap-2">
          <button
            type="button"
            onClick={loop.onSetStart}
            aria-label={t`Set loop start`}
            className={`${rowClass} justify-center bg-white/5`}
          >
            {t`Set A`}
          </button>
          <button
            type="button"
            onClick={loop.onSetEnd}
            aria-label={t`Set loop end`}
            disabled={loop.start == null}
            className={`${rowClass} justify-center bg-white/5`}
          >
            {t`Set B`}
          </button>
          <button
            type="button"
            onClick={loop.onClear}
            aria-label={t`Clear loop`}
            disabled={!hasLoop && loop.start == null && loop.end == null}
            className={`${rowClass} justify-center bg-white/5`}
          >
            {t`Clear`}
          </button>
        </div>
        {loop.onSave && hasLoop ? (
          <button
            type="button"
            onClick={loop.onSave}
            aria-label={t`Save this range as a clip`}
            className={`${rowClass} justify-center bg-white text-black hover:bg-white/90`}
          >
            {t`Save clip`}
          </button>
        ) : null}
      </div>
    ) : page === 'convert' && convert ? (
      <div className="flex flex-col">
        <button
          type="button"
          className={rowClass}
          onClick={() => {
            convert.onPlayConverted('stalled_unverified');
            close();
          }}
        >
          {t`Not playing well? Play converted`}
        </button>
        {convert.colorFix ? (
          <button
            type="button"
            className={rowClass}
            onClick={() => {
              convert.onPlayConverted('hdr_display');
              close();
            }}
          >
            {t`Colors look wrong? Play converted`}
          </button>
        ) : null}
      </div>
    ) : null;

  return (
    <div ref={container} className="relative">
      <button
        type="button"
        aria-label={t`Settings`}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        onClick={toggle}
        data-active={open || undefined}
        className={buttonClassName}
      >
        <SettingsGlyph className="h-[18px] w-[18px]" />
      </button>
      {open ? (
        <>
          {coarse ? (
            <div aria-hidden="true" className="fixed inset-0 z-40 bg-black/50" onClick={close} />
          ) : null}
          <div
            id={panelId}
            role="dialog"
            aria-label={pageTitle[page]}
            className={
              coarse
                ? 'fixed inset-x-0 bottom-0 z-50 max-h-[70dvh] overflow-y-auto rounded-t-2xl bg-black/90 px-2 pb-[max(0.75rem,env(safe-area-inset-bottom))] pt-2 backdrop-blur'
                : 'absolute bottom-full right-0 z-50 mb-3 max-h-[min(60vh,420px)] w-72 overflow-y-auto rounded-lg bg-black/90 p-1.5 shadow-2xl ring-1 ring-white/10 backdrop-blur'
            }
          >
            <div className="flex min-h-10 items-center gap-1 px-1.5 pb-1">
              {page !== 'root' ? (
                <button
                  type="button"
                  aria-label={t`Back`}
                  onClick={() => setPage('root')}
                  className="flex h-9 w-9 items-center justify-center rounded-full text-white/70 hover:bg-white/10 hover:text-white"
                >
                  <ChevronGlyph back className="h-4 w-4" />
                </button>
              ) : null}
              <p className="text-xs font-medium uppercase tracking-wider text-white/40">
                {pageTitle[page]}
              </p>
            </div>
            {body}
          </div>
        </>
      ) : null}
    </div>
  );
};
