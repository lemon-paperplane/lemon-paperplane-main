#!/bin/bash
# 清掉系统里多余的 LemonPaperplane.app，启动台/应用库只留 /Applications 那一份。
#
# 每次 xcodebuild（Xcode 里 ⌘B、命令行编译检查）都会在 DerivedData 或临时目录产出一份 .app，
# 系统会登记并被 Spotlight 收录，应用库里就会多出一个「LemonPaperplane」。
# 规则：构建产物（DerivedData、临时目录、dist 中间目录）注销登记并删除；
#      其他位置的副本只注销登记并列出来，不删（可能是用户自己放的）。
#
# 用法：scripts/clean-stale-apps.sh        （scripts/build-macos.sh 结束时会自动调用）
set -uo pipefail

APPNAME="LemonPaperplane"
OLD_APPNAME="Lemon Paperplane" # 改名前的名字：任何位置的旧名字副本都算多余
BUNDLE_ID="cn.lemonit.paperplane"
KEEP="/Applications/$APPNAME.app"
LSREGISTER=/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister

{
  "$LSREGISTER" -dump 2>/dev/null | awk '/^path:/{ $1=""; sub(/^ +/,""); sub(/ \(0x[0-9a-f]+\)$/,""); print }'
  mdfind "kMDItemCFBundleIdentifier == '$BUNDLE_ID'" 2>/dev/null
} | grep -E "/($APPNAME|$OLD_APPNAME)\.app$" | sort -u | while IFS= read -r p; do
  [ "$p" = "$KEEP" ] && continue
  case "$p" in
    "/Applications/$OLD_APPNAME.app")
      # 改名前装的那一份：新名字的还没装时它就是用户在用的那份，不碰；装好后才注销并移到废纸篓
      if [ -d "$p" ] && [ -d "$KEEP" ]; then
        "$LSREGISTER" -u "$p" >/dev/null 2>&1 || true
        mv "$p" "$HOME/.Trash/$OLD_APPNAME $(date +%H%M%S).app" && echo "旧名字的副本已移到废纸篓：$p"
      fi
      ;;
    */DerivedData/*|/private/tmp/*|/tmp/*|/private/var/folders/*|/var/folders/*|*/dist/.work-macos/*)
      "$LSREGISTER" -u "$p" >/dev/null 2>&1 || true
      if [ -d "$p" ]; then
        rm -rf "${p:?}"
        echo "已删除多余副本：$p"
      else
        echo "已注销登记（文件已不在）：$p"
      fi
      ;;
    *)
      "$LSREGISTER" -u "$p" >/dev/null 2>&1 || true
      echo "已注销登记，未删除（不是构建产物，请自行确认）：$p"
      ;;
  esac
done
exit 0
