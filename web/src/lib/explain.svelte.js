// Touch a word, read what it is. Anything with data-why="key" opens the bubble with the matching explanation (the bubble
// itself is in Bubble.svelte). The words are English: the page translates them.
export const bubble = $state({ key: '', name: '' });

export const WHY = {
  '2160p': '4K has four times more points than 1080p. The difference shows on a large screen.',
  '1080p': 'The definition of the Blu-ray. Fine on most screens.',
  '720p': 'A light picture, less sharp than 1080p.',
  av1: 'The most recent way to compress a picture: for the same beauty, the smallest file.',
  hevc: 'Also called H.265 or x265: for the same beauty, about half the room of H.264.',
  h264: 'The oldest of the three: it plays everywhere, but it takes the most room.',
  dv_hdr10plus: 'Both at once: Dolby Vision for the screens that know it, HDR10+ for the others. The best there is.',
  dv: 'The light is set scene by scene. The screen must know Dolby Vision; otherwise it shows the ordinary HDR10 when the file holds it.',
  hdr10plus: 'Like HDR10, but the light is set scene by scene. Samsung screens know it, for example.',
  hdr10: 'Brighter whites, deeper blacks and more colours than the ordinary picture. One setting for the whole film.',
  sdr: 'The ordinary picture, without HDR.',
  rate: 'How much data the picture receives each second. More is finer, but heavier. The colour tells its share of the Remux, the untouched copy of the disc, and AV1 needs less than H.264.',
  dome: 'Sound that also comes from above. It needs speakers or a sound bar made for it; otherwise it plays like ordinary sound.',
  'sound-wave': 'Nothing is lost: it is the sound of the disc, exactly. Heavy.',
  'sound-bars': 'Compressed sound: much lighter, and hard to tell from the original on most speakers.',
  prep: 'Audiograft searches the versions of a film and decides which ones are worth downloading. The second number is the most it does at once.',
  dl: 'The chosen versions are arriving. The second number is the most films downloaded at once.',
  asm: 'The best picture, the best sounds and the subtitles are put together in one file, without losing anything.',
  check: 'The whole new film is read to the end by the graphics chip, to be sure that it is not damaged. Only then does it take the place of yours.',
  sound: 'The added sounds are listened to from start to end by the processor.',
  saved: 'The room your files take less than before. When better versions are heavier, it can also grow.',
  won: 'What the files have now and did not have before, over the period chosen above.',
  net: 'What your films read and write on your home network. It does not use your Internet.',
  chip: 'The graphics chip reads the pictures to check them, so that the processor stays free for the rest.',
  cpu: 'It puts the files together and reads the sounds. At 100 %, the line goes as fast as this server can.',
  disk: 'The free room of the download drive. Under the limit you set, nothing new is downloaded until there is room.',
};
