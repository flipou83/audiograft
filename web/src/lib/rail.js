// The whole work on a film, cut into its steps (see rail.go): what each is called, and the colour of its part of the bar.
export const RAIL = {
  get: ['Download it', 'var(--c-dl)'],
  unpack: ['Repair and unpack', 'var(--c-dl)'],
  compare: ['Compare the sound', 'var(--c-asm)'],
  join: ['Put the tracks together', 'var(--c-asm)'],
  video: ['Same picture, bit for bit', 'var(--c-asm)'],
  audio: ['Same sound, bit for bit', 'var(--c-asm)'],
  sync: ['The sound is in time', 'var(--c-asm)'],
  whole: ['The whole picture', 'var(--c-check)'],
  sound: ['Listen to the added sound', 'var(--c-check)'],
  place: ['Put the file in its place', 'var(--c-done)'],
};
export const nameOf = (s) => RAIL[s.id]?.[0] ?? s.id;
export const colorOf = (s) => RAIL[s.id]?.[1] ?? 'var(--c)';
