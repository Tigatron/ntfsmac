import Foundation
import IOKit

/// Connection-scoped IOMedia handles, never a persistent volume UUID.
/// The two full-width entry IDs are packed into a fixed 128-bit wire field.
public enum MediaSession {
    private static func entry(_ name: String) -> io_service_t {
        guard let query = IOBSDNameMatching(kIOMainPortDefault, 0, name) else { return 0 }
        return IOServiceGetMatchingService(kIOMainPortDefault, query)
    }

    private static func identifier(_ handle: io_service_t, _ name: String, whole: Bool) -> UInt64? {
        var number: UInt64 = 0
        guard IOObjectConformsTo(handle, "IOMedia") != 0,
              IORegistryEntryCreateCFProperty(handle, "BSD Name" as CFString, kCFAllocatorDefault, 0)?.takeRetainedValue() as? String == name,
              IORegistryEntryCreateCFProperty(handle, "Whole" as CFString, kCFAllocatorDefault, 0)?.takeRetainedValue() as? Bool == whole,
              IORegistryEntryGetRegistryEntryID(handle,&number) == KERN_SUCCESS, number != 0
        else { return nil }
        return number
    }

    private static func descendant(_ child:io_service_t, of parent:io_service_t, depth:Int = 0) -> Bool {
        var up:io_registry_entry_t = 0
        guard depth < 16, IORegistryEntryGetParentEntry(child,kIOServicePlane,&up) == KERN_SUCCESS else { return false }
        defer { IOObjectRelease(up) }
        return IOObjectIsEqualTo(up,parent) != 0 || descendant(up,of:parent,depth:depth+1)
    }

    public static func token(_ device: String) -> String? {
        guard device.utf8.count <= 30, let m = device.wholeMatch(of: /(disk[0-9]+)s[0-9]+/) else { return nil }
        let parent = String(m.1)
        let w = entry(parent)
        guard w != 0 else { return nil }
        defer { IOObjectRelease(w) }
        let s = entry(device)
        guard s != 0 else { return nil }
        defer { IOObjectRelease(s) }
        guard let a = identifier(w,parent,whole:true), let b = identifier(s,device,whole:false),
              a != b, descendant(s,of:w) else { return nil }
        return String(format:"%08X-%04X-%04X-%04X-%012llX", UInt32(a >> 32), UInt32(a >> 16 & 65535),
                      UInt32(a & 65535), UInt32(b >> 48), b & 0xffffffffffff)
    }

    public static func info(_ device:String) -> [String:Any]? {
        guard device.utf8.count <= 30,device.wholeMatch(of:/disk[0-9]+(?:s[0-9]+)?/) != nil else { return nil }
        let p = Process(), pipe = Pipe()
        p.executableURL = URL(fileURLWithPath:"/usr/sbin/diskutil")
        p.arguments = ["info","-plist",device]
        p.standardInput = FileHandle.nullDevice
        p.standardError = FileHandle.nullDevice
        p.standardOutput = pipe
        do { try p.run() } catch { return nil }
        let timeout = DispatchWorkItem { if p.isRunning { p.terminate() } }
        DispatchQueue.global(qos:.utility).asyncAfter(deadline:.now()+4,execute:timeout)
        defer {timeout.cancel()}
        let bytes = pipe.fileHandleForReading.readDataToEndOfFile()
        p.waitUntilExit()
        guard p.terminationStatus == 0, bytes.count <= 262144,
              let info = try? PropertyListSerialization.propertyList(from:bytes,format:nil) as? [String:Any],
              info["DeviceIdentifier"] as? String == device else { return nil }
        return info
    }

    public static func accepts(_ device:String, child:[String:Any], parent:[String:Any], write:Bool) -> Bool {
        guard let m = device.wholeMatch(of: /(disk[0-9]+)s[0-9]+/),
              child["DeviceIdentifier"] as? String == device,
              child["WholeDisk"] as? Bool == false, child["PartitionMapPartition"] as? Bool == true,
              child["Internal"] as? Bool == false, parent["Internal"] as? Bool == false,
              child["ParentWholeDisk"] as? String == String(m.1),
              parent["DeviceIdentifier"] as? String == String(m.1),
              parent["WholeDisk"] as? Bool == true,
              parent["VirtualOrPhysical"] as? String == "Physical",
              child["VirtualOrPhysical"] == nil || child["VirtualOrPhysical"] as? String == "Physical",
              child["Content"] as? String == "Windows_NTFS",
              parent["Content"] as? String == "FDisk_partition_scheme",
              child["FilesystemType"] == nil || (child["FilesystemType"] as? String)?.lowercased() == "ntfs"
        else { return false }
        if write {
            for info in [child,parent] {
                guard info["WritableMedia"] as? Bool == true, info["MediaReadOnly"] as? Bool != true,
                      info["ReadOnlyMedia"] as? Bool != true else { return false }
            }
            if let path = child["MountPoint"] as? String, !path.isEmpty {
                guard child["WritableVolume"] as? Bool == false, child["FilesystemType"] as? String == "ntfs" else { return false }
            }
        }
        return true
    }

    public static func checked(_ device:String, expected:String, write:Bool) -> [String:Any]? {
        guard token(device) == expected, let child = info(device),
              let id = child["ParentWholeDisk"] as? String, let parent = info(id),
              accepts(device,child:child,parent:parent,write:write), token(device) == expected else { return nil }
        return child
    }
}
