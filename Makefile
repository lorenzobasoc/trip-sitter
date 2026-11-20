.PHONY: testdeps

testdeps:
	uv venv --python 3.13 testdata/.venv
	uv pip install --python testdata/.venv -r testdata/sampleapp/backend/requirements.txt
	npm install --prefix testdata/sampleapp/frontend
