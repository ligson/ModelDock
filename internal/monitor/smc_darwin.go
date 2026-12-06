//go:build darwin && cgo

package monitor

/*
#cgo LDFLAGS: -framework IOKit -framework CoreFoundation
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <IOKit/IOKitLib.h>

typedef struct { char major,minor,build,reserved; uint16_t release; } vers_t;
typedef struct { uint16_t version,length; uint32_t cpuPLimit,gpuPLimit,memPLimit; } limit_t;
typedef struct { uint32_t dataSize,dataType; char dataAttributes; } info_t;
typedef struct { uint32_t key; vers_t vers; limit_t limit; info_t info; char result,status,data8; uint32_t data32; uint8_t bytes[32]; } smc_data;
static io_connect_t conn;
static uint32_t key4(const char *s) { uint32_t k=0; for(int i=0;i<4;i++) k=(k<<8)|(uint8_t)s[i]; return k; }
static int call(smc_data *in, smc_data *out) { size_t n=sizeof(*out); return IOConnectCallStructMethod(conn,2,in,sizeof(*in),out,&n); }
static int open_smc() { io_service_t service=IOServiceGetMatchingService(kIOMainPortDefault,IOServiceMatching("AppleSMC")); if(!service)return -1; kern_return_t r=IOServiceOpen(service,mach_task_self(),0,&conn); IOObjectRelease(service); return r==KERN_SUCCESS?0:-1; }
static void close_smc() { if(conn){IOServiceClose(conn);conn=0;} }
static float read_key(const char *name) { smc_data in={0},out={0}; in.key=key4(name); in.data8=9; if(call(&in,&out)!=0)return -999; uint32_t size=out.info.dataSize,type=out.info.dataType; memset(&in,0,sizeof(in)); in.key=key4(name); in.info.dataSize=size; in.data8=5; if(call(&in,&out)!=0)return -999; if(type==0x666c7420 && size>=4){float v;memcpy(&v,out.bytes,4);return v;} if(type==0x73703738 && size>=2){int16_t v=((uint8_t)out.bytes[0]<<8)|(uint8_t)out.bytes[1];return (float)v/256.0;} return -999; }
static int fan_count(){ smc_data in={0},out={0}; in.key=key4("FNum"); in.data8=9; if(call(&in,&out)!=0)return 0; uint32_t size=out.info.dataSize; memset(&in,0,sizeof(in)); in.key=key4("FNum"); in.info.dataSize=size; in.data8=5; if(call(&in,&out)!=0 || size<1)return 0; return (int)out.bytes[0]; }
static float fan_value(int i){char key[5];snprintf(key,5,"F%dAc",i);return read_key(key);}
*/
import "C"
import "unsafe"

func platformSensors() (float64, bool, float64, bool) {
	if C.open_smc() != 0 {
		return 0, false, 0, false
	}
	defer C.close_smc()
	key := C.CString("Tp01")
	temperature := float64(C.read_key(key))
	C.free(unsafe.Pointer(key))
	if temperature < -100 {
		key = C.CString("TC0P")
		temperature = float64(C.read_key(key))
		C.free(unsafe.Pointer(key))
	}
	temperatureOK := temperature > -50 && temperature < 150
	fanCount := int(C.fan_count())
	fan := float64(0)
	if fanCount > 0 {
		fan = float64(C.fan_value(0))
	}
	return temperature, temperatureOK, fan, fanCount > 0
}

func platformGPUTemperature() (float64, bool) {
	if C.open_smc() != 0 {
		return 0, false
	}
	defer C.close_smc()
	for _, name := range []string{"Tg0f", "Tg0j", "Tg0d", "Tg0b", "Tg0h", "Tg0l", "Tg0p", "Tg0t"} {
		key := C.CString(name)
		value := float64(C.read_key(key))
		C.free(unsafe.Pointer(key))
		if value > -50 && value < 150 {
			return value, true
		}
	}
	return 0, false
}
