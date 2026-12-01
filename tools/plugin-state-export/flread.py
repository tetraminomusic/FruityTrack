"""Read-only FLP/FST event framing from the FL Multitack/FruityHub reader."""
import struct


def read_fl(data, fields=None):
    if len(data)<22 or data[:4]!=b'FLhd' or data[14:18]!=b'FLdt':
        return []
    if struct.unpack_from('<I',data,4)[0]!=6:
        raise ValueError('invalid FLhd size')
    end=22+struct.unpack_from('<I',data,18)[0]
    if end>len(data):
        raise ValueError('truncated FLdt')
    events=[]
    major=0
    pos=22
    while pos<end:
        event=data[pos]
        pos+=1
        if event<64 or event==172 and major>=26:
            length=1
        elif event<128:
            length=2
        elif event<192:
            length=4
        else:
            length=0
            for shift in range(0,42,7):
                if pos>=end:
                    raise ValueError('truncated FLP event length')
                byte=data[pos]
                pos+=1
                length|=(byte&127)<<shift
                if byte<128:
                    break
            else:
                raise ValueError('excessive FLP event length')
        if length>end-pos:
            raise ValueError(f'truncated event {event}')
        value=data[pos:pos+length] if fields is None or event==199 or event in fields else b''
        pos+=length
        if event==199:
            prefix=value.split(b'.',1)[0].rstrip(b'\0')
            if prefix.isdigit():
                major=int(prefix)
        events.append((event,value))
    return events
