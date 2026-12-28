/*
 * pvm_xinput.c: LD_PRELOAD helper for Xtigervnc that exposes a virtual
 * XInput 2.2 XIDirectTouch touchscreen ("PVM Touchscreen") fed over a
 * private AF_UNIX SOCK_DGRAM socket ($PVM_TOUCH_SOCK).
 *
 * Keeping the touchscreen inside the X server reaches every X11 client
 * (including strictly confined snaps such as Ubuntu's Firefox) and enables
 * native 1:1 continuous touch scrolling, pinch-zoom, text-selection handles,
 * and long-press menus.
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <limits.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

typedef unsigned long Atom;
typedef struct ValuatorMask ValuatorMask;
typedef int (*DeviceProc)(void *dev, int what);

static struct {
    void **serverClient;
    void *(*AddInputDevice)(void *client, DeviceProc proc, int autoStart);
    int (*ActivateDevice)(void *dev, int sendevent);
    int (*EnableDevice)(void *dev, int sendevent);
    Atom (*MakeAtom)(const char *string, unsigned len, int makeit);
    void (*AssignTypeAndName)(void *dev, Atom type, const char *name);
    int (*InitPointerDeviceStruct)(void *dev, uint8_t *map, int numButtons, Atom *btn_labels,
                                   void *controlProc, int numMotionEvents, int numAxes, Atom *axes_labels);
    void (*InitValuatorAxisStruct)(void *dev, int axnum, Atom label, int minval, int maxval,
                                   int resolution, int min_res, int max_res, int mode);
    int (*InitTouchClassDeviceStruct)(void *dev, unsigned int max_touches, unsigned int mode, unsigned int num_axes);
    int (*SetScrollValuator)(void *dev, int axnum, int type, double increment, int flags);
    void (*QueuePointerEvents)(void *dev, int type, int buttons, int flags, const ValuatorMask *mask);
    ValuatorMask *(*valuator_mask_new)(int num_valuators);
    void (*valuator_mask_zero)(ValuatorMask *mask);
    void (*valuator_mask_set_double)(ValuatorMask *mask, int valuator, double data);
    void (*QueueTouchEvents)(void *dev, int type, uint32_t ddx_touchid, int flags, const ValuatorMask *mask);
    void (*mieqProcessInputEvents)(void);
    int (*SetNotifyFd)(int fd, void (*notify)(int fd, int ready, void *data), int mask, void *data);
    void *NoopDDA;
    uint8_t *screenInfo;
    int (*AddCallback)(void **list, void (*cb)(void **, void *, void *), void *data);
    void **XaceHooks;
    void **ClientStateCallback;
    int *IReqCode;
    pid_t (*GetClientPid)(void *client);
    const char *(*GetClientCmdName)(void *client);
} fn;

#define DEVICE_INIT 0
#define Relative 0
#define Absolute 1
#define POINTER_RELATIVE (1 << 1)
#define SCROLL_TYPE_VERTICAL 8
#define SCROLL_TYPE_HORIZONTAL 9
#define XIDirectTouch 1
#define MotionNotify_Ev 6
#define EnterNotify_Ev 7
#define LeaveNotify_Ev 8
#define GenericEvent_Ev 35
#define XI_Motion_Ev 6
#define XI_Enter_Ev 7
#define XI_Leave_Ev 8
#define XI_TouchBegin 18
#define XI_TouchUpdate 19
#define XI_TouchEnd 20
#define XIPointerEmulated_Flag (1U << 16)
#define XACE_RECEIVE_ACCESS_HOOK 6
#define BadAccess_Code 10
#define X_NOTIFY_READ 1
#define MAX_ACTIVE_TOUCHES 32
#define MAX_TOUCH_CLIENTS 64

struct XaceReceiveAccessRec {
    void *client;
    void *pWin;
    const uint8_t *events;
    int count;
    int status;
};

struct TouchPacket {
    uint8_t op;      /* 1=begin, 2=update, 3=end, 4=reset all active, 5=smooth scroll delta (nx, ny) */
    uint8_t pad[3];
    uint32_t touch_id;
    double nx;       /* normalized [0.0, 1.0) across live X screen width, or horiz scroll delta for op=5 */
    double ny;       /* normalized [0.0, 1.0) across live X screen height, or vert scroll delta for op=5 */
};

struct ActiveTouch {
    uint32_t id;
    double vx;
    double vy;
};

struct TouchClientEntry {
    void *client;
    uint8_t filter_emulated_motion;
};

static pthread_t g_main_tid;
static int g_is_xserver = 0;
static int g_init_done = 0;
static int g_can_sync_dims = 0;
static void *g_dev = NULL;
static ValuatorMask *g_mask = NULL;
static void *g_scroll_dev = NULL;
static ValuatorMask *g_scroll_mask = NULL;
static struct ActiveTouch g_active[MAX_ACTIVE_TOUCHES];
static int g_active_count = 0;
static uint16_t g_touch_dev_id = 0;
static int g_in_touch_dispatch = 0;
static struct TouchClientEntry g_touch_clients[MAX_TOUCH_CLIENTS];
static int g_touch_client_count = 0;

static int is_chromium_name(const char *s) {
    if (!s || !*s) {
        return 0;
    }
    return strcasestr(s, "chromium") != NULL || strcasestr(s, "chrome") != NULL ||
           strcasestr(s, "electron") != NULL || strcasestr(s, "msedge") != NULL ||
           strcasestr(s, "brave") != NULL;
}

static uint8_t detect_chromium_client(void *client) {
    if (fn.GetClientPid) {
        pid_t pid = fn.GetClientPid(client);
        if (pid > 0) {
            char link_path[64];
            char exe_path[PATH_MAX];
            snprintf(link_path, sizeof(link_path), "/proc/%ld/exe", (long)pid);
            ssize_t n = readlink(link_path, exe_path, sizeof(exe_path) - 1);
            if (n > 0) {
                exe_path[n] = '\0';
                if (is_chromium_name(exe_path)) {
                    return 1;
                }
                char *slash = strrchr(exe_path, '/');
                if (slash && slash > exe_path) {
                    size_t dir_len = (size_t)(slash - exe_path);
                    char probe_path[PATH_MAX];
                    static const char *const kMarkers[] = {
                        "/v8_context_snapshot.bin",
                        "/chrome_100_percent.pak",
                    };
                    for (size_t i = 0; i < sizeof(kMarkers) / sizeof(kMarkers[0]); i++) {
                        size_t mlen = strlen(kMarkers[i]);
                        if (dir_len + mlen < sizeof(probe_path)) {
                            memcpy(probe_path, exe_path, dir_len);
                            memcpy(probe_path + dir_len, kMarkers[i], mlen + 1);
                            if (access(probe_path, F_OK) == 0) {
                                return 1;
                            }
                        }
                    }
                }
            }
        }
    }
    if (fn.GetClientCmdName) {
        const char *cmd = fn.GetClientCmdName(client);
        if (cmd && is_chromium_name(cmd)) {
            return 1;
        }
    }
    return 0;
}

static int client_needs_touch_motion_filter(void *client) {
    if (!client) {
        return 0;
    }
    for (int i = 0; i < g_touch_client_count; i++) {
        if (g_touch_clients[i].client == client) {
            return g_touch_clients[i].filter_emulated_motion;
        }
    }
    uint8_t filter = detect_chromium_client(client);
    if (g_touch_client_count < MAX_TOUCH_CLIENTS) {
        g_touch_clients[g_touch_client_count].client = client;
        g_touch_clients[g_touch_client_count].filter_emulated_motion = filter;
        g_touch_client_count++;
    } else {
        memmove(g_touch_clients, g_touch_clients + 1, (MAX_TOUCH_CLIENTS - 1) * sizeof(g_touch_clients[0]));
        g_touch_clients[MAX_TOUCH_CLIENTS - 1].client = client;
        g_touch_clients[MAX_TOUCH_CLIENTS - 1].filter_emulated_motion = filter;
    }
    return filter;
}

static void forget_touch_client(void *client) {
    if (!client) {
        return;
    }
    for (int i = 0; i < g_touch_client_count; i++) {
        if (g_touch_clients[i].client == client) {
            g_touch_clients[i] = g_touch_clients[--g_touch_client_count];
            return;
        }
    }
}

static void on_client_state(void **list, void *closure, void *calldata) {
    (void)list;
    (void)closure;
    if (!calldata) {
        return;
    }
    void *client = NULL;
    memcpy(&client, calldata, sizeof(client));
    forget_touch_client(client);
}

/*
 * Chromium < M160 (including Electron 45) omits SlavePointer touchscreens
 * from TouchFactory::touch_device_lookup_, causing Xorg's pointer-emulated
 * XI_Motion and synchronous core MotionNotify/EnterNotify/LeaveNotify events
 * during touch dispatch to be misclassified as hardware mouse events that
 * immediately dismiss touch selection handles and floating quick menus.
 * Suppress those redundant pointer-emulated motion/crossing events ONLY for
 * Chromium/Electron clients: GTK3 clients (such as Thunar's ExoIconView) rely
 * on pointer-emulated XI_Motion to keep GDK's pointer coordinates in sync, and
 * dropping it causes stale-coordinate drag-and-drop grabs on TouchBegin.
 */
static void on_xace_receive(void **list, void *closure, void *calldata) {
    (void)list;
    (void)closure;
    struct XaceReceiveAccessRec *rec = (struct XaceReceiveAccessRec *)calldata;
    if (!rec || rec->status != 0 || !rec->events || rec->count < 1) {
        return;
    }
    const uint8_t *ev = rec->events;
    uint8_t type = ev[0];
    if (type == GenericEvent_Ev) {
        if (fn.IReqCode && *fn.IReqCode > 0 && ev[1] != (uint8_t)(*fn.IReqCode)) {
            return;
        }
        uint32_t ev_len = 0;
        memcpy(&ev_len, ev + 4, sizeof(ev_len));
        uint16_t evtype = 0;
        memcpy(&evtype, ev + 8, sizeof(evtype));
        if (evtype == XI_TouchBegin && ev_len >= 7) {
            uint16_t sourceid = 0;
            memcpy(&sourceid, ev + 52, sizeof(sourceid));
            if (g_touch_dev_id == 0 && (g_in_touch_dispatch || g_active_count > 0)) {
                g_touch_dev_id = sourceid;
            }
            if (g_touch_dev_id == 0 || sourceid == g_touch_dev_id) {
                (void)client_needs_touch_motion_filter(rec->client);
            }
            return;
        }
        if (evtype == XI_Motion_Ev && ev_len >= 7) {
            uint16_t sourceid = 0;
            uint32_t flags = 0;
            memcpy(&sourceid, ev + 52, sizeof(sourceid));
            memcpy(&flags, ev + 56, sizeof(flags));
            if ((flags & XIPointerEmulated_Flag) && (g_touch_dev_id == 0 || sourceid == g_touch_dev_id) &&
                client_needs_touch_motion_filter(rec->client)) {
                rec->status = BadAccess_Code;
            }
            return;
        }
        if ((evtype == XI_Enter_Ev || evtype == XI_Leave_Ev) && g_in_touch_dispatch &&
            client_needs_touch_motion_filter(rec->client)) {
            rec->status = BadAccess_Code;
        }
        return;
    }
    if ((type == MotionNotify_Ev || type == EnterNotify_Ev || type == LeaveNotify_Ev) &&
        g_in_touch_dispatch && client_needs_touch_motion_filter(rec->client)) {
        rec->status = BadAccess_Code;
    }
}

static int find_active(uint32_t id) {
    for (int i = 0; i < g_active_count; i++) {
        if (g_active[i].id == id) {
            return i;
        }
    }
    return -1;
}

static double clamp_axis(double n) {
    /* Xorg scale_to_desktop maps [min, max+1) -> [0, screen_size). */
    double v = n * 65536.0;
    if (v < 0.0) {
        return 0.0;
    }
    if (v > 65535.999) {
        return 65535.999;
    }
    return v;
}

static void queue_touch(int xi_type, uint32_t id, double vx, double vy) {
    fn.valuator_mask_zero(g_mask);
    fn.valuator_mask_set_double(g_mask, 0, vx);
    fn.valuator_mask_set_double(g_mask, 1, vy);
    /* Expose a fingertip contact diameter so Chromium TouchHandle hit-tests
     * around the teardrop instead of clamping to 0.5 DIP radius. */
    fn.valuator_mask_set_double(g_mask, 2, 24.0);
    fn.QueueTouchEvents(g_dev, xi_type, id, 0, g_mask);
}

static int scroll_dev_proc(void *dev, int what) {
    if (what == DEVICE_INIT) {
        uint8_t map[8] = {0, 1, 2, 3, 4, 5, 6, 7};
        Atom btn_labels[7] = {
            fn.MakeAtom("Button Left", 11, 1),
            fn.MakeAtom("Button Middle", 13, 1),
            fn.MakeAtom("Button Right", 12, 1),
            fn.MakeAtom("Button Wheel Up", 15, 1),
            fn.MakeAtom("Button Wheel Down", 17, 1),
            fn.MakeAtom("Button Horiz Wheel Left", 23, 1),
            fn.MakeAtom("Button Horiz Wheel Right", 24, 1),
        };
        Atom axes_labels[4] = {
            fn.MakeAtom("Rel X", 5, 1),
            fn.MakeAtom("Rel Y", 5, 1),
            fn.MakeAtom("Rel Horiz Scroll", 16, 1),
            fn.MakeAtom("Rel Vert Scroll", 15, 1),
        };
        if (!fn.InitPointerDeviceStruct(dev, map, 7, btn_labels, fn.NoopDDA, 256, 4, axes_labels)) {
            return 1;
        }
        fn.InitValuatorAxisStruct(dev, 0, axes_labels[0], -1, -1, 0, 0, 0, Relative);
        fn.InitValuatorAxisStruct(dev, 1, axes_labels[1], -1, -1, 0, 0, 0, Relative);
        fn.InitValuatorAxisStruct(dev, 2, axes_labels[2], -1, -1, 0, 0, 0, Relative);
        fn.InitValuatorAxisStruct(dev, 3, axes_labels[3], -1, -1, 0, 0, 0, Relative);
        if (!fn.SetScrollValuator(dev, 2, SCROLL_TYPE_HORIZONTAL, 120.0, 0)) {
            return 1;
        }
        if (!fn.SetScrollValuator(dev, 3, SCROLL_TYPE_VERTICAL, 120.0, 0)) {
            return 1;
        }
    }
    return 0;
}

static int touch_dev_proc(void *dev, int what) {
    if (what == DEVICE_INIT) {
        uint8_t map[4] = {0, 1, 2, 3};
        Atom btn_labels[3] = {
            fn.MakeAtom("Button Left", 11, 1),
            fn.MakeAtom("Button Middle", 13, 1),
            fn.MakeAtom("Button Right", 12, 1),
        };
        Atom axes_labels[3] = {
            fn.MakeAtom("Abs MT Position X", 17, 1),
            fn.MakeAtom("Abs MT Position Y", 17, 1),
            fn.MakeAtom("Abs MT Touch Major", 18, 1),
        };
        if (!fn.InitPointerDeviceStruct(dev, map, 3, btn_labels, fn.NoopDDA, 256, 3, axes_labels)) {
            return 1;
        }
        fn.InitValuatorAxisStruct(dev, 0, axes_labels[0], 0, 65535, 10000, 0, 10000, Absolute);
        fn.InitValuatorAxisStruct(dev, 1, axes_labels[1], 0, 65535, 10000, 0, 10000, Absolute);
        fn.InitValuatorAxisStruct(dev, 2, axes_labels[2], 0, 255, 10000, 0, 10000, Absolute);
        if (!fn.InitTouchClassDeviceStruct(dev, 16, XIDirectTouch, 3)) {
            return 1;
        }
    }
    return 0;
}

/*
 * Xtigervnc does not call update_desktop_dimensions() on RandR screen resize,
 * leaving screenInfo.{x, y, width, height} at the initial -geometry size.
 * Position/touch scaling reads those fields, so sync them from ScreenRec
 * bounds whenever the LP64 layout passes startup self-validation.
 */
static int compute_desktop_bounds(const uint8_t *si, int32_t *ox, int32_t *oy, int32_t *ow, int32_t *oh) {
    int32_t n = 0;
    memcpy(&n, si + 0x2c, sizeof(n));
    if (n < 1 || n > 16) {
        return 0;
    }
    int32_t min_x = INT32_MAX;
    int32_t min_y = INT32_MAX;
    int32_t max_x = INT32_MIN;
    int32_t max_y = INT32_MIN;
    for (int32_t i = 0; i < n; i++) {
        const uint8_t *scr = NULL;
        memcpy(&scr, si + 0x30 + (size_t)i * sizeof(void *), sizeof(scr));
        if (!scr) {
            return 0;
        }
        int16_t sx = 0, sy = 0, sw = 0, sh = 0;
        memcpy(&sx, scr + 0x08, sizeof(sx));
        memcpy(&sy, scr + 0x0a, sizeof(sy));
        memcpy(&sw, scr + 0x0c, sizeof(sw));
        memcpy(&sh, scr + 0x0e, sizeof(sh));
        if (sw <= 0 || sh <= 0) {
            return 0;
        }
        if (sx < min_x) {
            min_x = sx;
        }
        if (sy < min_y) {
            min_y = sy;
        }
        if (sx + sw > max_x) {
            max_x = sx + sw;
        }
        if (sy + sh > max_y) {
            max_y = sy + sh;
        }
    }
    if (max_x <= min_x || max_y <= min_y) {
        return 0;
    }
    *ox = min_x;
    *oy = min_y;
    *ow = max_x - min_x;
    *oh = max_y - min_y;
    return 1;
}

static void sync_desktop_dimensions(void) {
    if (!g_can_sync_dims || !fn.screenInfo) {
        return;
    }
    int32_t bx = 0, by = 0, bw = 0, bh = 0;
    if (!compute_desktop_bounds(fn.screenInfo, &bx, &by, &bw, &bh)) {
        return;
    }
    int32_t cur[4] = {0, 0, 0, 0};
    memcpy(cur, fn.screenInfo + 0x138, sizeof(cur));
    int32_t next[4] = {bx, by, bw, bh};
    if (memcmp(cur, next, sizeof(cur)) != 0) {
        memcpy(fn.screenInfo + 0x138, next, sizeof(next));
    }
}

static void on_sock_ready(int fd, int ready, void *data) {
    (void)ready;
    (void)data;
    if (!g_dev || !g_mask) {
        return;
    }
    sync_desktop_dimensions();
    struct TouchPacket pkt;
    int touch_processed = 0;
    int scroll_processed = 0;
    while (recv(fd, &pkt, sizeof(pkt), MSG_DONTWAIT) == (ssize_t)sizeof(pkt)) {
        if (pkt.op == 5) {
            if (g_scroll_dev && g_scroll_mask && fn.QueuePointerEvents) {
                fn.valuator_mask_zero(g_scroll_mask);
                if (pkt.nx != 0.0) {
                    fn.valuator_mask_set_double(g_scroll_mask, 2, pkt.nx);
                }
                if (pkt.ny != 0.0) {
                    fn.valuator_mask_set_double(g_scroll_mask, 3, pkt.ny);
                }
                fn.QueuePointerEvents(g_scroll_dev, MotionNotify_Ev, 0, POINTER_RELATIVE, g_scroll_mask);
                scroll_processed = 1;
            }
            continue;
        }
        if (pkt.op == 4) {
            for (int i = 0; i < g_active_count; i++) {
                queue_touch(XI_TouchEnd, g_active[i].id, g_active[i].vx, g_active[i].vy);
                touch_processed = 1;
            }
            g_active_count = 0;
            continue;
        }
        double vx = clamp_axis(pkt.nx);
        double vy = clamp_axis(pkt.ny);
        int idx = find_active(pkt.touch_id);
        if (pkt.op == 1) {
            if (idx >= 0) {
                g_active[idx].vx = vx;
                g_active[idx].vy = vy;
                queue_touch(XI_TouchUpdate, pkt.touch_id, vx, vy);
                touch_processed = 1;
            } else if (g_active_count < MAX_ACTIVE_TOUCHES) {
                g_active[g_active_count].id = pkt.touch_id;
                g_active[g_active_count].vx = vx;
                g_active[g_active_count].vy = vy;
                g_active_count++;
                queue_touch(XI_TouchBegin, pkt.touch_id, vx, vy);
                touch_processed = 1;
            }
        } else if (pkt.op == 2) {
            if (idx >= 0) {
                g_active[idx].vx = vx;
                g_active[idx].vy = vy;
                queue_touch(XI_TouchUpdate, pkt.touch_id, vx, vy);
                touch_processed = 1;
            }
        } else if (pkt.op == 3) {
            if (idx >= 0) {
                g_active[idx] = g_active[--g_active_count];
                queue_touch(XI_TouchEnd, pkt.touch_id, vx, vy);
                touch_processed = 1;
            }
        }
    }
    if (touch_processed) {
        g_in_touch_dispatch = 1;
        fn.mieqProcessInputEvents();
        g_in_touch_dispatch = 0;
    } else if (scroll_processed) {
        /* Flush smooth-scroll events outside g_in_touch_dispatch so core/legacy
         * scroll delivery is never suppressed by on_xace_receive. */
        fn.mieqProcessInputEvents();
    }
}

#define LOAD_SYM(name)                                                                                                 \
    do {                                                                                                               \
        fn.name = dlsym(RTLD_DEFAULT, #name);                                                                          \
        if (!fn.name) {                                                                                                \
            return;                                                                                                    \
        }                                                                                                              \
    } while (0)

__attribute__((constructor)) static void pvm_xinput_ctor(void) {
    g_main_tid = pthread_self();
    LOAD_SYM(serverClient);
    LOAD_SYM(AddInputDevice);
    LOAD_SYM(ActivateDevice);
    LOAD_SYM(EnableDevice);
    LOAD_SYM(MakeAtom);
    LOAD_SYM(AssignTypeAndName);
    LOAD_SYM(InitPointerDeviceStruct);
    LOAD_SYM(InitValuatorAxisStruct);
    LOAD_SYM(InitTouchClassDeviceStruct);
    LOAD_SYM(valuator_mask_new);
    LOAD_SYM(valuator_mask_zero);
    LOAD_SYM(valuator_mask_set_double);
    LOAD_SYM(QueueTouchEvents);
    LOAD_SYM(mieqProcessInputEvents);
    LOAD_SYM(SetNotifyFd);
    LOAD_SYM(NoopDDA);
    /* Optional: absent in non-Xorg binaries or unexpected builds. */
    fn.SetScrollValuator = dlsym(RTLD_DEFAULT, "SetScrollValuator");
    fn.QueuePointerEvents = dlsym(RTLD_DEFAULT, "QueuePointerEvents");
    fn.screenInfo = (uint8_t *)dlsym(RTLD_DEFAULT, "screenInfo");
    fn.AddCallback = dlsym(RTLD_DEFAULT, "AddCallback");
    fn.XaceHooks = (void **)dlsym(RTLD_DEFAULT, "XaceHooks");
    fn.ClientStateCallback = (void **)dlsym(RTLD_DEFAULT, "ClientStateCallback");
    fn.IReqCode = (int *)dlsym(RTLD_DEFAULT, "IReqCode");
    fn.GetClientPid = dlsym(RTLD_DEFAULT, "GetClientPid");
    fn.GetClientCmdName = dlsym(RTLD_DEFAULT, "GetClientCmdName");
    /* Keep child helpers spawned by Xtigervnc (such as sh/xkbcomp) clean. */
    unsetenv("LD_PRELOAD");
    g_is_xserver = 1;
}

static void pvm_xinput_setup(void) {
    const char *env_path = getenv("PVM_TOUCH_SOCK");
    if (!env_path || !*env_path) {
        return;
    }
    char sock_path[sizeof(((struct sockaddr_un *)0)->sun_path)];
    size_t len = strlen(env_path);
    unsetenv("PVM_TOUCH_SOCK");
    if (len >= sizeof(sock_path)) {
        return;
    }
    memcpy(sock_path, env_path, len + 1);

    unlink(sock_path);
    int fd = socket(AF_UNIX, SOCK_DGRAM | SOCK_NONBLOCK | SOCK_CLOEXEC, 0);
    if (fd < 0) {
        return;
    }
    struct sockaddr_un addr;
    memset(&addr, 0, sizeof(addr));
    addr.sun_family = AF_UNIX;
    memcpy(addr.sun_path, sock_path, len + 1);
    if (bind(fd, (struct sockaddr *)&addr, sizeof(addr)) < 0) {
        close(fd);
        return;
    }
    chmod(sock_path, 0600);

    void *dev = fn.AddInputDevice(*fn.serverClient, touch_dev_proc, 1);
    if (!dev) {
        close(fd);
        unlink(sock_path);
        return;
    }
    fn.AssignTypeAndName(dev, fn.MakeAtom("TOUCHSCREEN", 11, 1), "PVM Touchscreen");
    if (fn.ActivateDevice(dev, 1) != 0 || !fn.EnableDevice(dev, 1)) {
        close(fd);
        unlink(sock_path);
        return;
    }
    ValuatorMask *mask = fn.valuator_mask_new(3);
    if (!mask) {
        close(fd);
        unlink(sock_path);
        return;
    }
    g_mask = mask;
    g_dev = dev;
    if (fn.SetScrollValuator && fn.QueuePointerEvents) {
        void *sdev = fn.AddInputDevice(*fn.serverClient, scroll_dev_proc, 1);
        if (sdev) {
            fn.AssignTypeAndName(sdev, fn.MakeAtom("MOUSE", 5, 1), "PVM Smooth Scroll");
            if (fn.ActivateDevice(sdev, 1) == 0 && fn.EnableDevice(sdev, 1)) {
                ValuatorMask *smask = fn.valuator_mask_new(4);
                if (smask) {
                    g_scroll_mask = smask;
                    g_scroll_dev = sdev;
                }
            }
        }
    }
    if (fn.screenInfo) {
        int32_t bx = 0, by = 0, bw = 0, bh = 0;
        if (compute_desktop_bounds(fn.screenInfo, &bx, &by, &bw, &bh)) {
            int32_t cur[4] = {0, 0, 0, 0};
            memcpy(cur, fn.screenInfo + 0x138, sizeof(cur));
            if (cur[0] == bx && cur[1] == by && cur[2] == bw && cur[3] == bh) {
                g_can_sync_dims = 1;
            }
        }
    }
    if (fn.AddCallback && fn.XaceHooks) {
        fn.AddCallback(&fn.XaceHooks[XACE_RECEIVE_ACCESS_HOOK], on_xace_receive, NULL);
    }
    if (fn.AddCallback && fn.ClientStateCallback) {
        fn.AddCallback(fn.ClientStateCallback, on_client_state, NULL);
    }
    fn.SetNotifyFd(fd, on_sock_ready, X_NOTIFY_READ, NULL);
}

int epoll_wait(int epfd, struct epoll_event *events, int maxevents, int timeout) {
    static int (*real_epoll_wait)(int, struct epoll_event *, int, int) = NULL;
    if (!real_epoll_wait) {
        real_epoll_wait = dlsym(RTLD_NEXT, "epoll_wait");
    }
    if (g_is_xserver && !g_init_done && pthread_equal(pthread_self(), g_main_tid)) {
        g_init_done = 1;
        pvm_xinput_setup();
    }
    return real_epoll_wait(epfd, events, maxevents, timeout);
}
