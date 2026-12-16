export CGO_ENABLED=0

build:
	go build

start:
	centrifugo.exe

serve:
	centrifugo.exe serve

# 生成永久连接 token
gentoken:
#	.\centrifugo.exe gentoken -c .\config.json -u dms-server-queue --ttl -1 -q --channels '$$device:auth,$$device:event'
	.\centrifugo.exe gentoken -c .\config.json -u html --ttl -1 -q --channels '$$device:auth,$$device:event'

# 生成永久订阅 token，channel 必须是 $device:event
gensubtoken:
	.\centrifugo.exe gensubtoken -c .\config.json -u dms-server-queue -s '$$device:event' --ttl -1 -q

# 校验订阅token
checksubtoken:
	.\centrifugo.exe checksubtoken -c .\config.json "token"

# 校验token
checktoken:
#	.\centrifugo.exe checktoken -c .\config.json "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJjaGFubmVscyI6WyIkZGV2aWNlOmF1dGgiLCIkZGV2aWNlOmV2ZW50Il0sInN1YiI6ImRtcy1zZXJ2ZXItcXVldWUiLCJpYXQiOjE3OTczODkxODN9.XwuGItxnEyyad7CG-rH6HIDTaXX2aHwq325FgDgpZPg"		
	.\centrifugo.exe checktoken -c .\config.json "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJjaGFubmVscyI6WyIkZGV2aWNlOmF1dGgiLCIkZGV2aWNlOmV2ZW50Il0sInN1YiI6Imh0bWwiLCJpYXQiOjE3OTczODkzMTR9.jwtb_yafh91RHFmEkQkUoSlTkAAxsHNMprcEy3VGZdQ"		
