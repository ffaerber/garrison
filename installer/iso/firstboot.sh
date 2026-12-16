#!/usr/bin/env bash
# installer/iso/firstboot.sh: the first boot of a machine the install image
# set up (garrison-firstboot.service), on its console. It runs Garrison's
# installer from /opt/garrison: with the answers the image brought
# (/etc/garrison/answers.env), or else the setup screen asks for them.
# Done, it says where to go on, also above every login prompt
# (/etc/issue.d/garrison.issue); failed, it says where the log is, and
# runs again at the next boot. The log keeps everything but the recovery
# key, which the installer shows only on the console, to be written down.
set -uo pipefail
cd /opt/garrison
log=/var/log/garrison-install.log
answers=/etc/garrison/answers.env
clear
echo "Garrison: setting up this machine. This takes 15 to 30 minutes."
echo "The log: $log"
echo
args=()
[ -s "$answers" ] && args=(--answers "$answers")
# Through script(1), so the installer has the console as its terminal, for
# the setup screen, and everything is in the log too. Whether it worked is
# the mark it leaves, not script's status, which said otherwise once.
touch "$log" && chmod 600 "$log"
rm -f /etc/garrison/installed
# A try that ended with the machine (a crash, the power) may have left
# packages half installed, and apt refuses everything until they are done.
dpkg --configure -a >>"$log" 2>&1 || true
script --quiet --return --command "./install.sh ${args[*]} && mkdir -p /etc/garrison && touch /etc/garrison/installed" "$log"
rc=$?
sed -i '/AGE-SECRET-KEY-/d' "$log"
if [ -e /etc/garrison/installed ]; then
  mkdir -p /etc/issue.d
  link=$(cat /etc/garrison/setup-link 2>/dev/null || true)
  {
    echo "Garrison is installed on \\n (\\4)."
    [ -z "$link" ] || echo "Finish its setup in a browser: $link"
    echo
  } > /etc/issue.d/garrison.issue
  echo
  echo "Garrison is installed."
  [ -z "$link" ] || echo "Finish its setup in a browser: $link"
  echo
  echo "Write down the recovery key above: it is shown only now."
else
  echo
  echo "The installer failed ($rc). Its log: $log"
  echo "It runs again at the next boot; or log in and run: sudo /opt/garrison/install.sh"
fi
echo
# The login prompt clears the screen: it waits for Enter (half an hour at
# most), so the recovery key can be written down.
read -r -t 1800 -p "Press Enter for the login prompt. " _ || true
exit 0
