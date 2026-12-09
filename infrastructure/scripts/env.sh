# Source this inside Linux/WSL to use the private toolchain.
export MP_HOME="${MP_HOME:-$HOME/.matchpoint}"
_mp_sys="$MP_HOME/sysroot/usr"
export PATH="$MP_HOME/go/bin:$MP_HOME/gopath/bin:$MP_HOME/bin:$_mp_sys/bin:$PATH"
export LD_LIBRARY_PATH="$_mp_sys/lib/x86_64-linux-gnu:$_mp_sys/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
export LIBRARY_PATH="$_mp_sys/lib/x86_64-linux-gnu"
export CMAKE_PREFIX_PATH="$_mp_sys"
export PKG_CONFIG_PATH="$_mp_sys/lib/x86_64-linux-gnu/pkgconfig:$_mp_sys/share/pkgconfig"
export CMAKE_ROOT_DIR="$_mp_sys"
export GOPATH="$MP_HOME/gopath"
export GOCACHE="$MP_HOME/gocache"
export GOTOOLCHAIN=local
export GOFLAGS=-buildvcs=false
unset _mp_sys
