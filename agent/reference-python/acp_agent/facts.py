import platform
import socket

import psutil

from acp_agent import __version__


def static_facts() -> dict:
    return {
        "hostname": socket.gethostname(),
        "os": platform.system().lower(),
        "arch": platform.machine(),
        "agent_version": __version__,
    }


def observed_state() -> dict:
    memory = psutil.virtual_memory()
    disk = psutil.disk_usage("/")
    return {
        "cpu_percent": psutil.cpu_percent(interval=None),
        "cpu_count": psutil.cpu_count(),
        "memory_percent": memory.percent,
        "memory_total_mb": memory.total // (1024 * 1024),
        "disk_percent": disk.percent,
        "disk_free_gb": disk.free // (1024 ** 3),
        "boot_time": psutil.boot_time(),
    }
