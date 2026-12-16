-- Only open and configure the dedicated installer volume.
tell application "Finder"
  set installer to disk "KotLetter"
  if POSIX path of (installer as alias) is not "/Volumes/KotLetter/" then error "Неожиданный путь образа."
  open installer
  delay 0.6
  tell container window of installer
    set current view to icon view
    set toolbar visible to false
    set statusbar visible to false
    set bounds to {170, 140, 830, 576}
    set opts to the icon view options of container window of installer
    set arrangement of opts to not arranged
    set icon size of opts to 112
    set text size of opts to 13
    set label position of opts to bottom
    set shows item info of opts to false
    set background picture of opts to file ".background:paper.tiff" of installer
  end tell
  set position of item "KotLetter.app" of installer to {168, 214}
  set position of item "Applications" of installer to {492, 214}
  update installer without registering applications
  delay 1
  close container window of installer
end tell
